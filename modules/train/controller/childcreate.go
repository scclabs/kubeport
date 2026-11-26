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

package controller

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// condChildCreate reports that a parent's child could not be created, with the
// API server's own error text. Before it existed, a refused child lived only in
// the operator log: the parent sat in a phase that looked like progress.
const condChildCreate = "ChildCreateFailed"

// childCreateFailed is the condition for a child create the API server refused
// or the client could not complete. The error text is kept verbatim: it is the
// reason the user needs, and paraphrasing a validation error loses the field.
func childCreateFailed(generation int64, err error) *metav1.Condition {
	return &metav1.Condition{
		Type: condChildCreate, Status: metav1.ConditionTrue, Reason: "CreateFailed",
		Message: err.Error(), ObservedGeneration: generation,
	}
}

// childCreateCleared is the condition once a later pass creates its children
// without error: the earlier refusal no longer describes the parent.
func childCreateCleared(generation int64) *metav1.Condition {
	return &metav1.Condition{
		Type: condChildCreate, Status: metav1.ConditionFalse, Reason: "Created",
		Message: "", ObservedGeneration: generation,
	}
}
