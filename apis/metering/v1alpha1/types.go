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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:validation:Enum=gpu-hour;cpu-hour;storage-gib-hour;registry-gib;object-gib;sandbox-second;gateway-hour
type UsageMetric string

const (
	// MetricGPUHour records accelerator card-hours.
	MetricGPUHour UsageMetric = "gpu-hour"
	// MetricCPUHour records CPU core-hours.
	MetricCPUHour UsageMetric = "cpu-hour"
	// MetricStorageGiBHour records persistent and parallel storage capacity.
	MetricStorageGiBHour UsageMetric = "storage-gib-hour"
	// MetricRegistryGiB records Harbor over-quota capacity.
	MetricRegistryGiB UsageMetric = "registry-gib"
	// MetricObjectGiB records object store capacity.
	MetricObjectGiB UsageMetric = "object-gib"
	// MetricSandboxSecond records sandbox claim seconds.
	MetricSandboxSecond UsageMetric = "sandbox-second"
	// MetricGatewayHour records dedicated HTTP/SSH gateway instance-hours.
	MetricGatewayHour UsageMetric = "gateway-hour"
)

// UsageRecord is one closed usage window for one billable subject.
// +kubebuilder:object:root=true
// +kubebuilder:resource:shortName=ur,categories=kubeport
// +kubebuilder:printcolumn:name="Metric",type=string,JSONPath=`.spec.metric`
// +kubebuilder:printcolumn:name="Quantity",type=string,JSONPath=`.spec.quantity`
// +kubebuilder:printcolumn:name="Window",type=string,JSONPath=`.spec.windowStart`
// +kubebuilder:printcolumn:name="Workspace",type=string,JSONPath=`.spec.workspace`
type UsageRecord struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec UsageRecordSpec `json:"spec,omitempty"`
}

// UsageRecordSpec is the immutable metering fact.
type UsageRecordSpec struct {
	// Workspace is the billed tenant.
	Workspace string `json:"workspace"`
	// Cluster is the compute cluster that produced the record.
	Cluster string `json:"cluster"`
	// WorkloadKind and WorkloadName identify the consuming object.
	// +optional
	WorkloadKind string `json:"workloadKind,omitempty"`
	// +optional
	WorkloadName string `json:"workloadName,omitempty"`
	// Metric is the billable dimension.
	Metric UsageMetric `json:"metric"`
	// Quantity is the metric amount as a decimal string, e.g. "12.5".
	// +kubebuilder:validation:Pattern=`^\d+(\.\d+)?$`
	Quantity string `json:"quantity"`
	// UnitPrice is the applied unit price at record time (decimal string).
	// +optional
	UnitPrice string `json:"unitPrice,omitempty"`
	// Amount is quantity × the effective price (decimal string).
	// +optional
	Amount string `json:"amount,omitempty"`
	// Currency is the ISO code of Amount.
	// +kubebuilder:default=CNY
	// +optional
	Currency string `json:"currency,omitempty"`
	// WindowStart / WindowEnd bound the measurement window.
	WindowStart metav1.Time `json:"windowStart"`
	// +optional
	WindowEnd *metav1.Time `json:"windowEnd,omitempty"`
	// BillingMode echoes the workload billing mode.
	// +kubebuilder:validation:Enum=subscription;elastic;spot;free
	// +optional
	BillingMode string `json:"billingMode,omitempty"`
	// InstanceType and ResourcePool enable cost breakdowns.
	// +optional
	InstanceType string `json:"instanceType,omitempty"`
	// +optional
	ResourcePool string `json:"resourcePool,omitempty"`
	// ExternalLabels carries opaque upstream product metadata (such as order_id,
	// end_user_id, cost_center) verbatim without interpretation by the cluster.
	// +optional
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
}

// +kubebuilder:object:root=true

// UsageRecordList contains a list of UsageRecord.
type UsageRecordList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []UsageRecord `json:"items"`
}

// BillingRule is the price catalogue entry used to convert usage into cost.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=br,categories=kubeport
// +kubebuilder:printcolumn:name="Metric",type=string,JSONPath=`.spec.metric`
// +kubebuilder:printcolumn:name="Price",type=string,JSONPath=`.spec.unitPrice`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type BillingRule struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   BillingRuleSpec   `json:"spec,omitempty"`
	Status BillingRuleStatus `json:"status,omitempty"`
}

// BillingRuleStatus reports validation of a BillingRule entry.
type BillingRuleStatus struct {
	// Phase is Ready | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Conditions describe validation readiness of the rule.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedGeneration is the last validated generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// BillingRuleSpec prices one metric for one pool / instance / billing mode.
type BillingRuleSpec struct {
	// Metric is the priced dimension.
	Metric UsageMetric `json:"metric"`
	// ResourcePool narrows the rule to one pool (empty = every pool).
	// +optional
	ResourcePool string `json:"resourcePool,omitempty"`
	// InstanceType narrows the rule to one flavor (empty = every flavor).
	// +optional
	InstanceType string `json:"instanceType,omitempty"`
	// BillingMode narrows the rule to one charge model.
	// +kubebuilder:validation:Enum=subscription;elastic;spot;free
	// +optional
	BillingMode string `json:"billingMode,omitempty"`
	// UnitPrice is the decimal price per unit.
	// +kubebuilder:validation:Pattern=`^\d+(\.\d+)?$`
	UnitPrice string `json:"unitPrice"`
	// Currency is the ISO code.
	// +kubebuilder:default=CNY
	// +optional
	Currency string `json:"currency,omitempty"`
	// FreeTier is the monthly quantity charged at zero (decimal string).
	// +kubebuilder:validation:Pattern=`^(\d+(\.\d+)?)?$`
	// +optional
	FreeTier string `json:"freeTier,omitempty"`
	// EffectiveFrom / EffectiveTo bound the rule's validity.
	// +optional
	EffectiveFrom *metav1.Time `json:"effectiveFrom,omitempty"`
	// +optional
	EffectiveTo *metav1.Time `json:"effectiveTo,omitempty"`
}

// +kubebuilder:object:root=true

// BillingRuleList contains a list of BillingRule.
type BillingRuleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BillingRule `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&UsageRecord{}, &UsageRecordList{},
		&BillingRule{}, &BillingRuleList{},
	)
}
