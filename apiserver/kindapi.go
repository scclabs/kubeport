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

package apiserver

import (
	"errors"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/scclabs/kubeport/apiserver/api"
)

// FromAPI maps a Kubernetes or api.Error into *api.Error.
func FromAPI(err error) *api.Error {
	var ae *api.Error
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case apierrors.IsNotFound(err):
		return api.NotFound(err.Error(), "")
	case apierrors.IsForbidden(err):
		return api.Forbidden(err.Error(), "kp-apiserver's ServiceAccount lacks Kubernetes RBAC permission for this resource")
	case apierrors.IsConflict(err):
		return &api.Error{Status: http.StatusConflict, Code: api.CodeConflict, Message: err.Error(), Retryable: true}
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return &api.Error{Status: http.StatusUnprocessableEntity, Code: api.CodeInvalid, Message: err.Error()}
	case apierrors.IsAlreadyExists(err):
		return &api.Error{Status: http.StatusConflict, Code: api.CodeAlreadyExists, Message: err.Error()}
	case apierrors.IsServerTimeout(err), apierrors.IsTimeout(err), apierrors.IsTooManyRequests(err):
		return &api.Error{Status: http.StatusServiceUnavailable, Code: api.CodeClusterBusy, Message: err.Error(), Retryable: true}
	default:
		return &api.Error{Status: http.StatusBadGateway, Code: api.CodeClusterError, Message: err.Error(), Retryable: true}
	}
}
