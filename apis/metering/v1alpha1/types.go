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

// UsageRecord is one closed physical usage window for one metered subject.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=ur,categories=kubeport
// +kubebuilder:printcolumn:name="Metric",type=string,JSONPath=`.spec.metric`
// +kubebuilder:printcolumn:name="Quantity",type=string,JSONPath=`.spec.quantity`
// +kubebuilder:printcolumn:name="Window",type=string,JSONPath=`.spec.windowStart`
// +kubebuilder:printcolumn:name="Workspace",type=string,JSONPath=`.spec.workspace`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type UsageRecord struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   UsageRecordSpec   `json:"spec,omitempty"`
	Status UsageRecordStatus `json:"status,omitempty"`
}

// UsageRecordStatus reports validation of a physical UsageRecord.
type UsageRecordStatus struct {
	// Phase is Recorded | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Conditions describe validation readiness of the record.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedGeneration is the last validated generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// UsageRecordSpec is the immutable physical metering fact.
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
	// QueueClass records the logical queue tier ("ondemand" | "spot") the workload ran in.
	// +optional
	QueueClass string `json:"queueClass,omitempty"`
	// ActualProvisioning records the physical node tier ("ondemand" | "tidal" | "iaas-spot" | "shared-devbox")
	// observed from node label capacity.scclabs.dev/provisioning.
	// +optional
	ActualProvisioning string `json:"actualProvisioning,omitempty"`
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

func init() {
	SchemeBuilder.Register(
		&UsageRecord{}, &UsageRecordList{},
	)
}
