// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// image-helper performs the three image productions BuildKit cannot express:
// snapshot (export a devbox's overlay upper dir), import (mirror a foreign
// image) and commit (turn a running workload's filesystem into a new image).
// It also relays `build`, because a build pod runs one binary per mode and a
// single entry point keeps the pod shape uniform.
//
// The result contract is one JSON line on stdout, last: the reconciler reads
// the pod's log tail and picks the last line that parses as a Result. Progress
// output is free to precede it.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/scclabs/kubeport/modules/image/pkg/imagehelper"
)

// Result is the one-line contract shared with modules/image.
//
// It is duplicated from imagebuild.Result on purpose: the helper is a separate
// binary that ships in its own image, and importing the module's package would
// tie the two release trains together for four field names. The reconciler
// validates the shape, so a drift is a failed build rather than a wrong status.
type Result struct {
	Image     string `json:"image"`
	Digest    string `json:"digest"`
	SizeBytes int64  `json:"sizeBytes"`
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx := context.Background()
	// The build pod carries the deployment's HTTP-registry exception in its
	// environment; nothing else in this binary needs configuring.
	if hosts := os.Getenv("KP_PLAINTEXT_REGISTRIES"); hosts != "" {
		imagehelper.SetPlaintextRegistries(strings.Split(hosts, ","))
	}
	var err error
	switch os.Args[1] {
	case "snapshot":
		err = runSnapshot(ctx, os.Args[2:])
	case "import":
		err = runImport(ctx, os.Args[2:])
	case "commit":
		err = runCommit(ctx, os.Args[2:])
	case "build":
		err = runBuild(ctx, os.Args[2:])
	case "version", "--version", "-v":
		_, _ = fmt.Fprintln(os.Stdout, "image-helper")
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		// stderr, and a non-zero exit: the pod fails and its log tail carries
		// this line into status.
		fmt.Fprintln(os.Stderr, "image-helper:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `image-helper commands:
  snapshot --source DEVBOX   --target IMAGE   export a devbox system disk
  commit   --source WORKLOAD --target IMAGE   commit a running workload's filesystem
  import   --source IMAGE    --target IMAGE   mirror an image between registries
  build    [buildctl args]                    run BuildKit (dockerfile frontend)
`)
}

// runSnapshot tars a devbox's overlay upper dir and pushes it as one layer.
//
// The upper dir is mounted at /source by the build pod (the devbox's system
// PVC, subPath "upper"), so the helper never talks to another pod: the volume
// is the contract between the two.
func runSnapshot(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	source := fs.String("source", "", "devbox name (recorded in the image history)")
	dir := fs.String("dir", envOr("KP_SNAPSHOT_DIR", "/source"), "directory holding the overlay upper layer")
	target := fs.String("target", "", "destination image")
	base := fs.String("base", envOr("KP_BUILD_BASE", ""), "base image this layer sits on")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *target == "" {
		return fmt.Errorf("snapshot: --target is required")
	}
	layer, diffID, err := imagehelper.LayerFromDir(ctx, *dir, imagehelper.Options{})
	if err != nil {
		return fmt.Errorf("snapshot %s: %w", *source, err)
	}
	return push(ctx, *target, *base, layer, []string{diffID},
		"kubeport snapshot of devbox "+*source)
}

// runCommit is snapshot for a running workload.
//
// It mounts the pod's root filesystem at /source (the build pod is privileged
// for exactly this reason) rather than reading through the kubelet, because
// the only supported way to read another pod's rootfs without a runtime socket
// is a hostPath mount plus an overlay view, which is what the caller sets up.
func runCommit(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("commit", flag.ContinueOnError)
	source := fs.String("source", "", "workload name (recorded in the image history)")
	dir := fs.String("dir", envOr("KP_COMMIT_DIR", "/source"), "directory holding the workload rootfs")
	target := fs.String("target", "", "destination image")
	base := fs.String("base", envOr("KP_BUILD_BASE", ""), "base image this layer sits on")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *target == "" {
		return fmt.Errorf("commit: --target is required")
	}
	layer, diffID, err := imagehelper.LayerFromDir(ctx, *dir, imagehelper.Options{})
	if err != nil {
		return fmt.Errorf("commit %s: %w", *source, err)
	}
	return push(ctx, *target, *base, layer, []string{diffID},
		"kubeport commit of workload "+*source)
}

// runImport mirrors an image by re-pushing its layers under the target name.
//
// A registry-to-registry copy would be cheaper, but Harbor's replication is
// project-scoped and the source is arbitrary; pulling and pushing through this
// pod is slow and certain, which is the side to be wrong on for an image a
// training job will pull from a cluster that cannot reach the internet.
func runImport(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	source := fs.String("source", "", "source image")
	target := fs.String("target", "", "destination image")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *source == "" || *target == "" {
		return fmt.Errorf("import: --source and --target are required")
	}
	srcRef, err := imagehelper.ParseRef(*source)
	if err != nil {
		return err
	}
	srcCred, _ := imagehelper.CredentialFromEnv(srcRef.Registry)
	src := imagehelper.NewClient(srcRef, srcCred)

	m, mraw, err := src.PullManifest(ctx, srcRef.Tag)
	if err != nil {
		return fmt.Errorf("import %s: %w", *source, err)
	}

	dstRef, err := imagehelper.ParseRef(*target)
	if err != nil {
		return err
	}
	dstCred, err := imagehelper.CredentialFromEnv(dstRef.Registry)
	if err != nil {
		return err
	}
	dst := imagehelper.NewClient(dstRef, dstCred)

	// The config blob is fetched and re-pushed so the target holds every blob
	// the manifest names: a manifest that references a missing config pulls as
	// "manifest unknown" and looks like a typo in the image name.
	var size int64
	_ = mraw
	cfg, err := src.GetBlob(ctx, m.Config.Digest)
	if err != nil {
		return fmt.Errorf("import %s: fetch config: %w", *source, err)
	}
	if _, err := dst.PushBlob(ctx, m.Config.MediaType, cfg); err != nil {
		return err
	}
	size += int64(len(cfg))
	for _, l := range m.Layers {
		blob, err := src.GetBlob(ctx, l.Digest)
		if err != nil {
			return fmt.Errorf("import %s: fetch layer %s: %w", *source, l.Digest, err)
		}
		if _, err := dst.PushBlob(ctx, l.MediaType, blob); err != nil {
			return err
		}
		size += int64(len(blob))
	}
	d, err := dst.PushManifest(ctx, &m)
	if err != nil {
		return err
	}
	return emit(Result{Image: dstRef.String(), Digest: d.Digest, SizeBytes: size})
}

// runBuild relays to BuildKit.
//
// The pod image is the BuildKit image for this mode, so buildctl is on PATH.
// exec rather than a client library keeps the helper's own dependency list
// free of BuildKit and matches what `buildctl` does in a build pod anyway.
func runBuild(ctx context.Context, args []string) error {
	bin := envOr("KP_BUILDCTL", "buildctl")
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("buildctl: %w", err)
	}
	// BuildKit's own --metadata-file is how a caller learns the digest. The
	// build pod asks for it; when it did not, the result line is the target.
	target := os.Getenv("KP_BUILD_TARGET")
	digest := ""
	if meta := os.Getenv("KP_BUILD_METADATA"); meta != "" {
		if raw, err := os.ReadFile(meta); err == nil {
			digest = imagehelper.DigestFromMetadata(raw)
		}
	}
	return emit(Result{Image: target, Digest: digest})
}

// push assembles and uploads a single-layer image.
func push(ctx context.Context, target, base string, layer []byte, diffIDs []string, comment string) error {
	ref, err := imagehelper.ParseRef(target)
	if err != nil {
		return err
	}
	// The credential is optional, and the push is attempted either way. A
	// registry the operator declared plaintext is a local or in-cluster one, and
	// those commonly serve anonymously — but whether this one does is a question
	// only the registry answers. Deciding it up front from the plaintext list
	// makes the helper answer for a registry that never asked, and it is a second
	// copy of a rule the scheme already applies; when the two disagree the push
	// fails for a reason that names neither. A push that does need a credential
	// fails with the registry's own 401, and the lookup error is attached to it.
	cred, credErr := imagehelper.CredentialFromEnv(ref.Registry)
	fail := func(err error) error {
		if credErr == nil {
			return err
		}
		// Both halves wrap: the push failure is the symptom and the lookup
		// failure is the cause, and a caller asking either question should not
		// have to parse the message to get an answer.
		return fmt.Errorf("%w (no registry credential for %q: %w; plaintext registries here: %q)",
			err, ref.Registry, credErr, imagehelper.PlaintextHosts())
	}
	// One line before the attempt, so the pod log carries the two things a
	// failure is read against: the scheme in use and the configured hosts, quoted
	// so a stray byte in either is visible rather than silently unequal.
	fmt.Fprintf(os.Stderr, "image-helper: pushing %s over %s (plaintext registries: %q)\n",
		ref.String(), imagehelper.Scheme(ref.Registry), imagehelper.PlaintextHosts())
	client := imagehelper.NewClient(ref, cred)

	// A base image contributes its own layers beneath the new one. Without it
	// the snapshot would be an image of /usr/bin/sleep and nothing else.
	var inherited []imagehelper.Descriptor
	var inheritedDiff []string
	if base != "" {
		inherited, inheritedDiff, err = inheritBase(ctx, base)
		if err != nil {
			return err
		}
	}

	layerDesc, err := client.PushBlob(ctx, imagehelper.MediaTypeLayerGzip, layer)
	if err != nil {
		return fail(err)
	}
	cfg, err := imagehelper.BuildConfig(layer, append(inheritedDiff, diffIDs...), comment, ref)
	if err != nil {
		return err
	}
	cfgDesc, err := client.PushBlob(ctx, imagehelper.MediaTypeConfig, cfg)
	if err != nil {
		return fail(err)
	}
	m := imagehelper.Manifest{
		SchemaVersion: 2,
		MediaType:     imagehelper.MediaTypeManifest,
		Config:        cfgDesc,
		Layers:        append(inherited, layerDesc),
	}
	d, err := client.PushManifest(ctx, &m)
	if err != nil {
		return fail(err)
	}
	return emit(Result{Image: ref.String(), Digest: d.Digest, SizeBytes: layerDesc.Size + cfgDesc.Size})
}

// inheritBase pulls the base image's manifest so its layers are listed in the
// new manifest and their diff ids stay in the config.
func inheritBase(ctx context.Context, base string) ([]imagehelper.Descriptor, []string, error) {
	ref, err := imagehelper.ParseRef(base)
	if err != nil {
		return nil, nil, err
	}
	cred, _ := imagehelper.CredentialFromEnv(ref.Registry)
	c := imagehelper.NewClient(ref, cred)
	m, raw, err := c.PullManifest(ctx, ref.Tag)
	if err != nil {
		return nil, nil, fmt.Errorf("read base image %s: %w", base, err)
	}
	cfgRaw, err := c.GetBlob(ctx, m.Config.Digest)
	if err != nil {
		return nil, nil, fmt.Errorf("read base image %s config: %w", base, err)
	}
	_ = raw
	return m.Layers, imagehelper.DiffIDsFromConfig(cfgRaw), nil
}

func emit(r Result) error {
	// One line, last. Anything the helper printed before is progress.
	_, err := fmt.Fprintf(os.Stdout, "\n{\"image\":%q,\"digest\":%q,\"sizeBytes\":%d}\n", r.Image, r.Digest, r.SizeBytes)
	return err
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
