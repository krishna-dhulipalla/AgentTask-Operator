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

package controller

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	api "agenttask.io/operator/api/v1alpha1"
	"agenttask.io/operator/internal/platform/sandbox"
)

var _ = Describe("AgentTask lifecycle", func() {
	var (
		task *api.AgentTask
		r    *AgentTaskReconciler
		key  client.ObjectKey
	)

	step := func() time.Duration {
		GinkgoHelper()
		result, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
		return result.RequeueAfter
	}

	read := func() {
		GinkgoHelper()
		task = &api.AgentTask{}
		Expect(k8sClient.Get(ctx, key, task)).To(Succeed())
	}

	start := func() {
		GinkgoHelper()
		Expect(k8sClient.Create(ctx, task)).To(Succeed())
		key = client.ObjectKeyFromObject(task)
		step() // finalizer
		step() // start time
		read()
		Expect(task.Status.Phase).To(Equal(api.AgentTaskPhasePending))
	}

	schedulePod := func() *corev1.Pod {
		GinkgoHelper()
		start()
		Expect(step()).To(BeNumerically(">", 0))
		read()
		Expect(task.Status.Phase).To(Equal(api.AgentTaskPhaseScheduled))
		pod := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: task.Status.PodRef.Name}, pod)).To(Succeed())
		Expect(task.Status.PodRef.UID).To(Equal(pod.UID))
		return pod
	}

	BeforeEach(func() {
		r = &AgentTaskReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		task = &api.AgentTask{
			ObjectMeta: metav1.ObjectMeta{GenerateName: "run-", Namespace: "default"},
			Spec: api.AgentTaskSpec{
				Backend:        backendPod,
				RuntimeProfile: "python3.11",
				TimeoutSeconds: 60,
				Code:           api.CodeSource{Source: "print(42)"},
			},
		}
	})

	It("projects only the requested code key and selects the requested Python version", func() {
		task.Spec.RuntimeProfile = "python3.10"
		task.Spec.Code = api.CodeSource{ConfigMapRef: &corev1.ConfigMapKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "scripts"},
			Key:                  "custom.py",
		}}
		pod := schedulePod()
		Expect(pod.Spec.Containers).To(HaveLen(1))
		Expect(pod.Spec.Containers[0].Image).To(Equal("python:3.10-slim"))
		Expect(pod.Spec.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
		Expect(pod.Spec.Volumes[0].ConfigMap.Items).To(Equal([]corev1.KeyToPath{
			{Key: "custom.py", Path: "entrypoint.py"},
		}))
	})

	It("schedules a wakeup for a quiet worker and records timeout only once", func() {
		pod := schedulePod()
		pod.Status.Phase = corev1.PodRunning
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		step()
		read()
		Expect(task.Status.Phase).To(Equal(api.AgentTaskPhaseRunning))
		Expect(step()).To(BeNumerically(">", 0))

		past := metav1.NewTime(time.Now().Add(-time.Hour))
		task.Status.StartTime = &past
		Expect(k8sClient.Status().Update(ctx, task)).To(Succeed())
		step()
		read()
		Expect(task.Status.Phase).To(Equal(api.AgentTaskPhaseTimeout))
		version := task.ResourceVersion
		step()
		read()
		Expect(task.ResourceVersion).To(Equal(version))
	})

	It("captures a fast exit even while an older sidecar is running", func() {
		pod := schedulePod()
		pod.Status.Phase = corev1.PodRunning
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name: containerTaskName,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				Message: `{"value":42}`,
			}},
		}}
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		step()
		read()
		Expect(task.Status.Phase).To(Equal(api.AgentTaskPhaseSucceeded))
		Expect(task.Status.Result.JSON).To(Equal(`{"value":42}`))
	})

	It("removes an image-pull failure instead of leaving a retrying Pod", func() {
		pod := schedulePod()
		pod.Status.Phase = corev1.PodPending
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
			Name:  containerTaskName,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"}},
		}}
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		step()
		read()
		Expect(task.Status.Phase).To(Equal(api.AgentTaskPhaseFailed))
		Expect(task.Status.Reason).To(Equal(string(api.AgentTaskReasonImagePullFailed)))
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pod), pod)
		if !errors.IsNotFound(err) {
			Expect(err).NotTo(HaveOccurred())
			Expect(pod.DeletionTimestamp).NotTo(BeNil())
		}
	})

	DescribeTable("uses completion time for TTL and preserves a terminal phase",
		func(phase api.AgentTaskPhase, canceled bool) {
			ttl := int32(600)
			task.Spec.TTLSecondsAfterFinished = &ttl
			task.Spec.Canceled = canceled
			start()
			past := metav1.NewTime(time.Now().Add(-time.Hour))
			now := metav1.Now()
			task.Status.StartTime = &past
			task.Status.CompletionTime = &now
			task.Status.Phase = phase
			Expect(k8sClient.Status().Update(ctx, task)).To(Succeed())
			Expect(step()).To(BeNumerically(">", 500*time.Second))
			read()
			Expect(task.Status.Phase).To(Equal(phase))
			task.Status.CompletionTime = &past
			Expect(k8sClient.Status().Update(ctx, task)).To(Succeed())
			step()
			step() // release the finalizer
			Expect(errors.IsNotFound(k8sClient.Get(ctx, key, &api.AgentTask{}))).To(BeTrue())
		},
		Entry("succeeded", api.AgentTaskPhaseSucceeded, false),
		Entry("failed", api.AgentTaskPhaseFailed, false),
		Entry("canceled", api.AgentTaskPhaseCanceled, true),
		Entry("timed out before a late cancellation", api.AgentTaskPhaseTimeout, true),
	)

	It("cancels a Sandbox without deleting an unrelated Pod with the same name", func() {
		task.Spec.Backend = backendSandbox
		start()
		step()
		read()
		Expect(task.Status.PodRef.Kind).To(Equal(sandbox.SandboxGVK.Kind))
		worker := client.ObjectKey{Namespace: key.Namespace, Name: task.Status.PodRef.Name}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: worker.Name, Namespace: worker.Namespace},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "other", Image: "busybox"}}},
		}
		Expect(k8sClient.Create(ctx, pod)).To(Succeed())
		task.Spec.Canceled = true
		Expect(k8sClient.Update(ctx, task)).To(Succeed())
		step()
		read()
		Expect(task.Status.Phase).To(Equal(api.AgentTaskPhaseCanceled))
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(sandbox.SandboxGVK)
		Expect(errors.IsNotFound(k8sClient.Get(ctx, worker, obj))).To(BeTrue())
		Expect(k8sClient.Get(ctx, worker, pod)).To(Succeed())
		Expect(pod.DeletionTimestamp).To(BeNil())
	})
})
