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

package cli

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// errHelpJSON ends a --help-json invocation.
//
// It is a sentinel rather than a quiet success because cobra's
// PersistentPreRunE has no other way to say "do not run this command": its
// only non-error exit path is to continue into RunE. Execute turns it back
// into a zero exit code.
var errHelpJSON = errors.New("help-json rendered")

// HelpJSONFlag is the persistent flag that turns an invocation into a
// description of the command it names.
//
// It exists for the same reason `kpctl schema` does: an agent that can read
// the exact flag types, defaults, enums and required markers does not have
// to guess them, so it does not hallucinate a task configuration.
const HelpJSONFlag = "help-json"

// Annotation keys besides cobra's own BashCompOneRequiredFlag that
// DescribeCommand understands. A command sets them with
// c.Flags().SetAnnotation(name, cli.RequiredAnnotation, []string{"true"}).
const (
	// RequiredAnnotation marks a flag required without making cobra enforce
	// it: for flags a command validates conditionally, where failing in
	// ValidateArgs would lose the structured error.
	RequiredAnnotation = "kubeport.dev/required"
	// EnumAnnotation lists a flag's accepted values explicitly, for the rare
	// case the help text cannot carry them.
	EnumAnnotation = "kubeport.dev/enum"
)

// CommandDoc is the machine-readable description of one command: the
// substance of `kpctl <command> --help`, minus the prose.
type CommandDoc struct {
	// Path is the space-separated command path, e.g. "kpctl sandbox claim".
	Path string `json:"path"`
	// Name is the leaf command name.
	Name string `json:"name"`
	// Use and Short are cobra's use line (with positional arguments) and
	// one-line summary.
	Use   string `json:"use"`
	Short string `json:"short"`
	// Long is the extended description, omitted when empty.
	Long string `json:"long,omitempty"`
	// Aliases are the alternative names the command answers to.
	Aliases []string `json:"aliases,omitempty"`
	// Runnable reports whether the command does work itself or only groups
	// subcommands.
	Runnable bool `json:"runnable"`
	// Args names the positional-argument contract in words, because cobra
	// keeps it as an opaque validator function.
	Args string `json:"args"`
	// Subcommands lists the child commands, sorted by name.
	Subcommands []string `json:"subcommands,omitempty"`
	// Flags lists every flag the command accepts, local and inherited,
	// sorted by name so two versions of kpctl diff cleanly.
	Flags []FlagDoc `json:"flags"`
}

// FlagDoc is one flag's type contract.
type FlagDoc struct {
	Name      string `json:"name"`
	Shorthand string `json:"shorthand,omitempty"`
	// Type is pflag's type name — bool, string, int, int32, stringSlice,
	// duration — or the custom type of a flag.Value.
	Type string `json:"type"`
	// Default is the flag's value when it is not passed: a bool, a number for
	// the numeric types, a list for the slice types, a duration string for
	// durations, a string otherwise. It is null when the flag has none.
	Default any `json:"default"`
	// Usage is the help text verbatim.
	Usage string `json:"usage"`
	// Required reports cobra's MarkFlagRequired state, the required
	// annotation, or a "(required)" marker in Usage.
	Required bool `json:"required"`
	// Enum lists the accepted values, derived from the help text or the
	// enum annotation. Empty when the flag takes no closed set of values.
	Enum []string `json:"enum,omitempty"`
	// Inherited marks a persistent flag declared on an ancestor command.
	Inherited bool `json:"inherited,omitempty"`
	// Hidden marks a flag left out of human help.
	Hidden bool `json:"hidden,omitempty"`
}

// DescribeCommand builds the machine-readable description of c.
//
// Its output is the contract --help-json prints: complete, sorted and free of
// presentation detail, so an agent can diff two versions of kpctl.
func DescribeCommand(c *cobra.Command) CommandDoc {
	doc := CommandDoc{
		Path:     c.CommandPath(),
		Name:     c.Name(),
		Use:      c.Use,
		Short:    c.Short,
		Long:     c.Long,
		Aliases:  append([]string(nil), c.Aliases...),
		Runnable: c.Runnable(),
		Args:     describeArgs(c),
		Flags:    collectFlags(c),
	}
	for _, sub := range c.Commands() {
		if !sub.IsAvailableCommand() {
			continue
		}
		doc.Subcommands = append(doc.Subcommands, sub.Name())
	}
	sort.Strings(doc.Subcommands)
	return doc
}

// describeTo answers a --help-json invocation on c.
//
// Any positional arguments the caller also typed are used to walk further
// down, so `kpctl sandbox --help-json claim` describes `sandbox claim`. An
// unknown name stops the walk: `kpctl devbox create --help-json` describes
// `create`, and `kpctl devbox nosuch --help-json` describes devbox rather
// than failing — describing a command is never itself an error.
//
// The target is the deepest command named on the line, which is also what
// cobra would have executed, so a parent that owns no RunE is described as a
// group of subcommands.
func describeTo(c *cobra.Command, args []string) {
	target := c
	if len(args) > 0 {
		line := append(strings.Fields(c.CommandPath()), args...)
		if deeper, _, err := c.Root().Find(line); err == nil && deeper != nil {
			target = deeper
		}
	}
	describeCommandToStdout(target)
}

// describeCommandToStdout is the one place --help-json output is produced, so
// the pre-run path and the help-function path cannot drift apart.
func describeCommandToStdout(c *cobra.Command) {
	c.InitDefaultHelpFlag()
	doc := DescribeCommand(c)
	if err := RenderCommandDoc(os.Stdout, &doc); err != nil {
		// Neither caller has an error return that survives to the top level:
		// the pre-run reports the sentinel, the help function reports nothing.
		// stdout is then empty, so the agent sees a non-zero exit instead of a
		// truncated document.
		_, _ = os.Stderr.WriteString("help-json: " + err.Error() + "\n")
	}
}

// helpJSONRequested reports whether this invocation asked to be described.
func helpJSONRequested(c *cobra.Command) bool {
	f := c.Flags().Lookup(HelpJSONFlag)
	return f != nil && f.Changed && f.Value.String() == "true"
}

// installHelpFunc wraps c and every command below it.
//
// Two hooks are needed, because cobra has two doors into a command and
// --help-json has to work through both:
//
//   - the help function, for `kpctl sandbox --help-json` on a command that
//     only groups subcommands (cobra answers it with help, and a parent never
//     runs a PersistentPreRunE);
//   - the argument validator, for `kpctl train submit --help-json` on a
//     command that requires positionals (cobra validates args before any
//     pre-run runs, so the required-name check would otherwise reject a
//     question about the command itself).
//
// The JSON itself is rendered from the pre-run, which is the only hook that
// can abandon execution.
func installHelpFunc(c *cobra.Command, fallback func(*cobra.Command, []string)) {
	c.SetHelpFunc(helpJSONOrDefault(fallback))
	if c.Args != nil {
		inner := c.Args
		c.Args = func(cmd *cobra.Command, args []string) error {
			if helpJSONRequested(cmd) {
				return nil
			}
			return inner(cmd, args)
		}
	}
	for _, sub := range c.Commands() {
		installHelpFunc(sub, fallback)
	}
}

// helpJSONOrDefault is the help function for every command.
//
// Cobra answers `--help` before any PersistentPreRunE runs, and a parent
// command that only groups subcommands never gets a pre-run at all, so
// `kpctl sandbox --help-json` would otherwise print the human summary. This
// catches that case and renders the JSON instead; every other invocation
// falls through to cobra's own help, unchanged.
func helpJSONOrDefault(fallback func(*cobra.Command, []string)) func(*cobra.Command, []string) {
	return func(c *cobra.Command, args []string) {
		if helpJSONRequested(c) {
			describeCommandToStdout(c)
			return
		}
		fallback(c, args)
	}
}

// RenderCommandDoc writes doc to w as indented JSON with a trailing newline.
//
// It deliberately bypasses ui.Render: --help-json always means JSON, whatever
// -o, KP_AGENT or an empty stdout would otherwise select, because its
// consumer is a pipe.
func RenderCommandDoc(w io.Writer, doc *CommandDoc) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

// collectFlags merges the command's own flags with the persistent flags it
// inherits from its ancestors. A local flag shadows an inherited one of the
// same name, which is how cobra resolves the invocation too.
//
// Inherited flags are gathered by walking the parents rather than by asking
// cobra for them: after ParseFlags has run, cobra has already merged the
// persistent flags into c.Flags(), and nothing there records where a flag was
// declared. The merge only ever copies down, so walking up is exact.
func collectFlags(c *cobra.Command) []FlagDoc {
	docs := make([]FlagDoc, 0, 16)
	seen := make(map[string]bool)
	c.LocalFlags().VisitAll(func(f *pflag.Flag) {
		seen[f.Name] = true
		docs = append(docs, describeFlag(f, false))
	})
	for p := c.Parent(); p != nil; p = p.Parent() {
		p.PersistentFlags().VisitAll(func(f *pflag.Flag) {
			if seen[f.Name] {
				return
			}
			seen[f.Name] = true
			docs = append(docs, describeFlag(f, true))
		})
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].Name < docs[j].Name })
	return docs
}

func describeFlag(f *pflag.Flag, inherited bool) FlagDoc {
	return FlagDoc{
		Name:      f.Name,
		Shorthand: f.Shorthand,
		Type:      f.Value.Type(),
		Default:   flagDefault(f),
		Usage:     f.Usage,
		Required:  flagRequired(f),
		Enum:      flagEnum(f),
		Inherited: inherited,
		Hidden:    f.Hidden,
	}
}

// flagDefault reports the flag's value when it is not passed. pflag keeps it
// as a string, so the common types are parsed back: an agent should not have
// to read "1" where the flag takes an integer.
func flagDefault(f *pflag.Flag) any {
	raw := f.DefValue
	switch f.Value.Type() {
	case "bool":
		return raw == "true"
	case "int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64",
		"float32", "float64", "count":
		return json.Number(raw)
	case "stringSlice", "stringArray", "intSlice":
		return sliceDefault(raw)
	case "duration":
		// pflag stores a Go duration; a custom flag.Value may store "0s".
		// Agents want the readable spelling, never raw nanoseconds.
		if d, err := time.ParseDuration(raw); err == nil {
			return d.String()
		}
		return raw
	default:
		return raw
	}
}

// sliceDefault turns pflag's "[a,b]" default spelling into a list.
func sliceDefault(raw string) []string {
	trimmed := strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]")
	out := []string{}
	if strings.TrimSpace(trimmed) == "" {
		return out
	}
	for _, p := range strings.Split(trimmed, ",") {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// flagRequired reports whether the flag must be passed.
//
// It unions the three ways this codebase says so: cobra's
// MarkFlagRequired (recorded as the bash-completion annotation), the
// RequiredAnnotation for conditionally required flags, and a "(required)"
// marker in the help text — which several kpctl commands use because a
// missing value is diagnosed by kp-hub, with a better hint than cobra's.
func flagRequired(f *pflag.Flag) bool {
	if _, ok := f.Annotations[cobra.BashCompOneRequiredFlag]; ok {
		return true
	}
	if _, ok := f.Annotations[RequiredAnnotation]; ok {
		return true
	}
	return strings.Contains(strings.ToLower(f.Usage), "(required)")
}

var (
	// enumColonRe matches "prefix: a|b|c" lists, e.g.
	// "output format: json|yaml|jsonl|table".
	enumColonRe = regexp.MustCompile(`:\s*([A-Za-z0-9][A-Za-z0-9_.-]*(?:\s*\|\s*[A-Za-z0-9][A-Za-z0-9_.-]*)+)`)
	// enumParenRe matches "prefix (a|b|c)" and "prefix (a | b | c)" lists.
	enumParenRe = regexp.MustCompile(`\(\s*([A-Za-z0-9][A-Za-z0-9_.-]*(?:\s*\|\s*[A-Za-z0-9][A-Za-z0-9_.-]*)+)\s*\)`)
	// enumBareRe matches a usage that is nothing but the list, e.g.
	// "Canary | RollingUpdate".
	enumBareRe = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9_.-]*(?:\s*\|\s*[A-Za-z0-9][A-Za-z0-9_.-]*)+)\s*$`)

	// enumTokenRe accepts only a value an agent could actually type: a single
	// token, optionally with digits, separators or a dotted suffix. It is
	// matched case-insensitively, because the help text capitalizes strategy
	// names ("Canary") even though agents may pass them either way.
	enumTokenRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
)

// flagEnum reports the flag's accepted values.
//
// cobra does not track enums, so they are recovered from the enum annotation
// when a command sets one, and otherwise from the help text. The text
// heuristic is deliberately narrow, because inventing a value an agent cannot
// pass is worse than reporting none. A help text yields an enum only if it
//
//  1. names the values after a colon — "output format: json|yaml|jsonl|table",
//     "filter by workload scope: devbox|aicoder|train|infer|rl|sandbox";
//  2. names them in parentheses — "strategy (Canary|RollingUpdate)"; or
//  3. is the list and nothing else — "Canary | RollingUpdate".
//
// Every member must look like a literal token and there must be at least two,
// so a sentence that merely contains "kind/name:path" or a vertical bar is
// not mistaken for an enum.
func flagEnum(f *pflag.Flag) []string {
	if vals, ok := f.Annotations[EnumAnnotation]; ok && len(vals) > 0 {
		return append([]string(nil), vals...)
	}
	for _, re := range []*regexp.Regexp{enumColonRe, enumParenRe, enumBareRe} {
		if vals := enumValues(re, f.Usage); vals != nil {
			return vals
		}
	}
	return nil
}

func enumValues(re *regexp.Regexp, usage string) []string {
	m := re.FindStringSubmatch(usage)
	if m == nil {
		return nil
	}
	parts := strings.Split(m[1], "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if !enumTokenRe.MatchString(strings.ToLower(p)) {
			return nil
		}
		out = append(out, p)
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// describeArgs names the positional-argument contract.
//
// cobra stores it only as a validator function, and every validator it ships
// is a closure that cannot be recognized by identity from another package.
// So: a runnable command with no validator accepts anything, a parent takes
// none, and anything else is left to the Use line, which spells the arity out
// ("submit NAME", "exec CLAIM -- COMMAND...").
func describeArgs(c *cobra.Command) string {
	switch {
	case c.Args == nil && c.Runnable():
		return "any"
	case c.Args == nil:
		return "none"
	default:
		return "custom"
	}
}
