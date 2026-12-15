/*
Copyright 2026 AgentTask Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"

	api "agenttask.io/operator/api/v1alpha1"
)

var _ = Describe("AgentTask admission", func() {
	var task *api.AgentTask

	BeforeEach(func() {
		task = &api.AgentTask{Spec: api.AgentTaskSpec{
			RuntimeProfile: "python3.11",
			TimeoutSeconds: 60,
			Code:           api.CodeSource{Source: "print(42)"},
		}}
	})

	It("accepts zero TTL and rejects negative TTL or unknown backends", func() {
		ttl := int32(0)
		task.Spec.TTLSecondsAfterFinished = &ttl
		Expect(validateAgentTask(task)).To(Succeed())
		ttl = -1
		Expect(validateAgentTask(task)).To(MatchError(ContainSubstring("ttlSecondsAfterFinished")))
		task.Spec.TTLSecondsAfterFinished = nil
		task.Spec.Backend = "unknown"
		Expect(validateAgentTask(task)).To(MatchError(ContainSubstring("backend")))
	})

	It("requires exactly one complete source and keeps the selected key immutable", func() {
		task.Spec.Code.Source = ""
		Expect(validateAgentTask(task)).To(HaveOccurred())
		ref := &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "scripts"}}
		task.Spec.Code.ConfigMapRef = ref
		Expect(validateAgentTask(task)).To(HaveOccurred())
		ref.Key = "run.py"
		Expect(validateAgentTask(task)).To(Succeed())

		old := task.DeepCopy()
		validator := &AgentTaskCustomValidator{}
		task.Spec.Canceled = true
		_, err := validator.ValidateUpdate(ctx, old, task)
		Expect(err).NotTo(HaveOccurred())
		ref.Key = "other.py"
		_, err = validator.ValidateUpdate(ctx, old, task)
		Expect(err).To(MatchError(ContainSubstring("immutable")))
		task.Spec.Code.Source = "print(1)"
		Expect(validateAgentTask(task)).To(HaveOccurred())
	})
})
