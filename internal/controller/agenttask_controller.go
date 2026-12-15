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
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/prometheus/client_golang/prometheus"

	executionv1alpha1 "agenttask.io/operator/api/v1alpha1"
	"agenttask.io/operator/internal/platform/sandbox"
)

var (
	tasksTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "agenttask_total_tasks",
			Help: "Total number of AgentTasks processed",
		},
		[]string{"phase", "reason"},
	)
	taskDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "agenttask_duration_seconds",
			Help:    "Time taken for AgentTask to reach terminal state",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"phase"},
	)
)

func init() {
	metrics.Registry.MustRegister(tasksTotal, taskDuration)
}

// AgentTaskReconciler reconciles a AgentTask object
type AgentTaskReconciler struct {
	client.Client
	Scheme    *runtime.Scheme
	APIReader client.Reader
}

const (
	agentTaskFinalizer = "execution.agenttask.io/finalizer"
	backendPod         = "pod"
	backendSandbox     = "sandbox"
	containerTaskName  = "task"
)

// +kubebuilder:rbac:groups=execution.agenttask.io,resources=agenttasks,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=execution.agenttask.io,resources=agenttasks/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=execution.agenttask.io,resources=agenttasks/finalizers,verbs=update
// +kubebuilder:rbac:groups=execution.agenttask.io,resources=sandboxes,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,verbs=get;list;watch

// Reconcile drives a task once and schedules the next time-based transition.
func (r *AgentTaskReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	task := &executionv1alpha1.AgentTask{}
	if err := r.Get(ctx, req.NamespacedName, task); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !task.DeletionTimestamp.IsZero() {
		if !controllerutil.ContainsFinalizer(task, agentTaskFinalizer) {
			return ctrl.Result{}, nil
		}
		if err := r.cleanupExecution(ctx, task); err != nil {
			return ctrl.Result{}, err
		}
		controllerutil.RemoveFinalizer(task, agentTaskFinalizer)
		return ctrl.Result{}, r.Update(ctx, task)
	}
	if controllerutil.AddFinalizer(task, agentTaskFinalizer) {
		return ctrl.Result{}, r.Update(ctx, task)
	}
	if task.Status.Phase == "" {
		task.Status.Phase = executionv1alpha1.AgentTaskPhasePending
		now := metav1.Now()
		task.Status.StartTime = &now
		return ctrl.Result{}, r.Status().Update(ctx, task)
	}

	// A late timer or cancellation must never overwrite a recorded outcome.
	if task.Status.Phase.IsTerminal() {
		return r.reconcileFinished(ctx, task)
	}
	if err := r.reconcileActive(ctx, task); err != nil {
		return ctrl.Result{}, err
	}
	if task.Status.Phase.IsTerminal() {
		return r.reconcileFinished(ctx, task)
	}

	// Pod watches deliver progress, but a quiet worker generates no deadline event.
	var delay time.Duration
	if deadline := taskDeadline(task); !deadline.IsZero() {
		delay = max(time.Millisecond, time.Until(deadline))
	}
	// The optional Sandbox CRD may be installed after manager startup.
	const sandboxPoll = 5 * time.Second
	if task.Status.PodRef.Kind == sandbox.SandboxGVK.Kind && (delay == 0 || delay > sandboxPoll) {
		delay = sandboxPoll
	}
	return ctrl.Result{RequeueAfter: delay}, nil
}

func taskDeadline(task *executionv1alpha1.AgentTask) time.Time {
	if task.Spec.TimeoutSeconds <= 0 || task.Status.StartTime == nil {
		return time.Time{}
	}
	return task.Status.StartTime.Add(time.Duration(task.Spec.TimeoutSeconds) * time.Second)
}

func (r *AgentTaskReconciler) reconcileActive(ctx context.Context, task *executionv1alpha1.AgentTask) error {
	if task.Spec.Canceled {
		return r.finish(ctx, task, executionv1alpha1.AgentTaskPhaseCanceled,
			string(executionv1alpha1.AgentTaskReasonCanceled), "Task was canceled by user request")
	}
	if deadline := taskDeadline(task); !deadline.IsZero() && !time.Now().Before(deadline) {
		return r.finish(ctx, task, executionv1alpha1.AgentTaskPhaseTimeout,
			string(executionv1alpha1.AgentTaskReasonTimeout), "Task execution exceeded the timeout limit.")
	}
	if task.Status.Phase == executionv1alpha1.AgentTaskPhasePending {
		return r.reconcilePending(ctx, task)
	}
	if task.Status.PodRef.Kind == sandbox.SandboxGVK.Kind {
		return r.reconcileSandbox(ctx, task)
	}
	return r.reconcilePod(ctx, task)
}

func (r *AgentTaskReconciler) reconcileFinished(ctx context.Context, task *executionv1alpha1.AgentTask) (ctrl.Result, error) {
	// Retry cleanup independently of the status write, even when no TTL was set.
	if err := r.cleanupExecution(ctx, task); err != nil {
		return ctrl.Result{}, err
	}
	if task.Spec.TTLSecondsAfterFinished == nil || task.Status.CompletionTime == nil {
		return ctrl.Result{}, nil
	}
	ttl := time.Duration(*task.Spec.TTLSecondsAfterFinished) * time.Second
	if delay := time.Until(task.Status.CompletionTime.Add(ttl)); delay > 0 {
		return ctrl.Result{RequeueAfter: delay}, nil
	}
	return ctrl.Result{}, client.IgnoreNotFound(r.Delete(ctx, task, client.Preconditions{UID: &task.UID}))
}

func (r *AgentTaskReconciler) reconcilePending(ctx context.Context, task *executionv1alpha1.AgentTask) error {
	log := logf.FromContext(ctx)
	log.Info("Reconciling Pending AgentTask", "name", task.Name)

	if err := task.Spec.ValidateExecution(); err != nil {
		return r.updatePhaseFailure(ctx, task, string(executionv1alpha1.AgentTaskReasonValidationFailed), err.Error())
	}
	backend, err := r.selectBackend(ctx, task)
	if err != nil {
		if !errors.IsBadRequest(err) {
			return err
		}
		return r.updatePhaseFailure(ctx, task, string(executionv1alpha1.AgentTaskReasonBackendSelectionFailed), err.Error())
	}
	image, err := r.resolveRuntimeProfile(ctx, task.Spec.RuntimeProfile, backend, task.Namespace)
	if err != nil {
		if !errors.IsBadRequest(err) {
			return err
		}
		return r.updatePhaseFailure(ctx, task, string(executionv1alpha1.AgentTaskReasonProfileResolutionFailed), err.Error())
	}
	cmName, err := r.ensureCodeConfigMap(ctx, task)
	if err != nil {
		return err
	}
	if err := r.ensureNetworkPolicy(ctx, task); err != nil {
		return err
	}

	// 4. Dispatch
	if backend == backendSandbox {
		// US-3.2: Creation
		sbManager := &sandbox.Manager{Client: r.Client}
		objRef, err := sbManager.EnsureSandbox(ctx, task, cmName, image)
		if err != nil {
			return err
		}
		task.Status.PodRef = *objRef
	} else {
		// Default to Pod
		if err := r.ensurePod(ctx, task, cmName, image); err != nil {
			return err
		}
	}

	// 5. Update Status
	task.Status.Phase = executionv1alpha1.AgentTaskPhaseScheduled
	return r.Status().Update(ctx, task)
}

func (r *AgentTaskReconciler) selectBackend(ctx context.Context, task *executionv1alpha1.AgentTask) (string, error) {
	if task.Spec.Backend == backendPod {
		return backendPod, nil
	}
	available, err := r.checkSandboxAvailability(ctx)
	if err != nil {
		return "", err
	}
	if available {
		return backendSandbox, nil
	}
	if task.Spec.Backend == backendSandbox {
		return "", errors.NewBadRequest("sandbox backend requested but not available")
	}
	return backendPod, nil
}

func (r *AgentTaskReconciler) checkSandboxAvailability(ctx context.Context) (bool, error) {
	// Check if the Sandbox CRD exists
	// We assume a hypothetical CRD name "sandboxes.execution.agenttask.io" for now
	crdName := "sandboxes.execution.agenttask.io"
	crd := &metav1.PartialObjectMetadata{}
	crd.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "apiextensions.k8s.io",
		Version: "v1",
		Kind:    "CustomResourceDefinition",
	})

	err := r.Get(ctx, types.NamespacedName{Name: crdName}, crd)
	if err != nil {
		if errors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (r *AgentTaskReconciler) ensureCodeConfigMap(ctx context.Context, task *executionv1alpha1.AgentTask) (string, error) {
	if task.Spec.Code.ConfigMapRef != nil {
		return task.Spec.Code.ConfigMapRef.Name, nil
	}

	// If source is provided, create a ConfigMap
	if task.Spec.Code.Source != "" {
		cmName := task.Name + "-code"
		cm := &corev1.ConfigMap{}
		err := r.Get(ctx, types.NamespacedName{Name: cmName, Namespace: task.Namespace}, cm)
		if err != nil && errors.IsNotFound(err) {
			cm = &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cmName,
					Namespace: task.Namespace,
					OwnerReferences: []metav1.OwnerReference{
						*metav1.NewControllerRef(task, executionv1alpha1.GroupVersion.WithKind("AgentTask")),
					},
				},
				Data: map[string]string{
					"entrypoint.py": task.Spec.Code.Source,
				},
			}
			if err := r.Create(ctx, cm); err != nil {
				return "", err
			}
		} else if err != nil {
			return "", err
		}
		if !metav1.IsControlledBy(cm, task) {
			return "", fmt.Errorf("code ConfigMap %s belongs to another owner", cmName)
		}
		return cmName, nil
	}
	return "", nil
}

func (r *AgentTaskReconciler) ensureNetworkPolicy(ctx context.Context, task *executionv1alpha1.AgentTask) error {
	npName := task.Name + "-netpol"
	np := &networkingv1.NetworkPolicy{}
	err := r.Get(ctx, types.NamespacedName{Name: npName, Namespace: task.Namespace}, np)
	if err != nil && errors.IsNotFound(err) {
		np = &networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{
				Name:      npName,
				Namespace: task.Namespace,
				OwnerReferences: []metav1.OwnerReference{
					*metav1.NewControllerRef(task, executionv1alpha1.GroupVersion.WithKind("AgentTask")),
				},
			},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{
					MatchLabels: map[string]string{
						"agenttask.io/task": task.Name,
					},
				},
				PolicyTypes: []networkingv1.PolicyType{
					networkingv1.PolicyTypeIngress,
					networkingv1.PolicyTypeEgress,
				},
				Ingress: []networkingv1.NetworkPolicyIngressRule{}, // Deny all ingress
				Egress:  []networkingv1.NetworkPolicyEgressRule{},  // Deny all egress
			},
		}
		if err := r.Create(ctx, np); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if !metav1.IsControlledBy(np, task) {
		return fmt.Errorf("network policy %s belongs to another owner", npName)
	}
	return nil
}

func (r *AgentTaskReconciler) ensurePod(ctx context.Context, task *executionv1alpha1.AgentTask, cmName string, image string) error {
	podName := task.Name + "-pod"
	pod := &corev1.Pod{}
	err := r.Get(ctx, types.NamespacedName{Name: podName, Namespace: task.Namespace}, pod)
	if err != nil && errors.IsNotFound(err) {
		// Prepare Security Contexts
		runAsNonRoot := true
		var runAsUser int64 = 1000
		automountToken := false
		allowPrivilegeEscalation := false
		readOnlyRootFilesystem := true

		code := &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: cmName},
		}
		if ref := task.Spec.Code.ConfigMapRef; ref != nil {
			code.Items = []corev1.KeyToPath{{Key: ref.Key, Path: "entrypoint.py"}}
			code.Optional = ref.Optional
		}

		labels := map[string]string{
			"agenttask.io/task": task.Name,
		}
		if task.Spec.Tenant != "" {
			labels["agenttask.io/tenant"] = task.Spec.Tenant
		}

		pod = &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      podName,
				Namespace: task.Namespace,
				Labels:    labels,
				OwnerReferences: []metav1.OwnerReference{
					*metav1.NewControllerRef(task, executionv1alpha1.GroupVersion.WithKind("AgentTask")),
				},
			},
			Spec: corev1.PodSpec{
				RestartPolicy:                corev1.RestartPolicyNever,
				AutomountServiceAccountToken: &automountToken,
				SecurityContext: &corev1.PodSecurityContext{
					RunAsNonRoot: &runAsNonRoot,
					RunAsUser:    &runAsUser,
					SeccompProfile: &corev1.SeccompProfile{
						Type: corev1.SeccompProfileTypeRuntimeDefault,
					},
				},
				Containers: []corev1.Container{
					{
						Name:    containerTaskName,
						Image:   image,
						Command: []string{"python", "/workspace/entrypoint.py"},
						Env: []corev1.EnvVar{
							{Name: "PYTHONDONTWRITEBYTECODE", Value: "1"},
							{Name: "PYTHONUNBUFFERED", Value: "1"},
						},
						TerminationMessagePath:   "/workspace/artifacts/result.json",
						TerminationMessagePolicy: corev1.TerminationMessageReadFile,
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: &allowPrivilegeEscalation,
							ReadOnlyRootFilesystem:   &readOnlyRootFilesystem,
							Capabilities: &corev1.Capabilities{
								Drop: []corev1.Capability{"ALL"},
							},
						},
						VolumeMounts: []corev1.VolumeMount{
							{
								Name:      "code",
								MountPath: "/workspace/entrypoint.py",
								SubPath:   "entrypoint.py",
								ReadOnly:  true,
							},
							{
								Name:      "tmp",
								MountPath: "/tmp",
							},
							{
								Name:      "artifacts",
								MountPath: "/workspace/artifacts",
							},
						},
						Resources: task.Spec.Resources,
					},
				},
				Volumes: []corev1.Volume{
					{
						Name: "code",
						VolumeSource: corev1.VolumeSource{
							ConfigMap: code,
						},
					},
					{
						Name: "tmp",
						VolumeSource: corev1.VolumeSource{
							EmptyDir: &corev1.EmptyDirVolumeSource{},
						},
					},
					{
						Name: "artifacts",
						VolumeSource: corev1.VolumeSource{
							EmptyDir: &corev1.EmptyDirVolumeSource{
								SizeLimit: resource.NewQuantity(100*1024*1024, resource.BinarySI), // 100Mi
							},
						},
					},
				},
			},
		}

		if err := r.Create(ctx, pod); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	if !metav1.IsControlledBy(pod, task) {
		return fmt.Errorf("pod %s belongs to another owner", podName)
	}
	task.Status.PodRef = corev1.ObjectReference{
		UID:       pod.UID,
		Kind:      "Pod",
		Name:      pod.Name,
		Namespace: pod.Namespace,
	}

	return nil
}

// Read workers directly to avoid confusing cache lag after creation with a missing worker.
func (r *AgentTaskReconciler) workerReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

func ownsWorker(task *executionv1alpha1.AgentTask, worker client.Object) bool {
	uid := task.Status.PodRef.UID
	return metav1.IsControlledBy(worker, task) && (uid == "" || uid == worker.GetUID())
}

func (r *AgentTaskReconciler) cleanupExecution(ctx context.Context, task *executionv1alpha1.AgentTask) error {
	ref := task.Status.PodRef
	if ref.Name == "" {
		// Creation may have succeeded before the Scheduled status write failed.
		if err := r.deleteWorker(ctx, task, task.Name+"-pod", &corev1.Pod{}); err != nil {
			return err
		}
		if task.Spec.Backend == backendPod {
			return nil
		}
		ref.Kind = sandbox.SandboxGVK.Kind
		ref.Name = task.Name + "-sandbox"
	}
	if ref.Kind == sandbox.SandboxGVK.Kind {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(sandbox.SandboxGVK)
		return r.deleteWorker(ctx, task, ref.Name, obj)
	}
	return r.deleteWorker(ctx, task, ref.Name, &corev1.Pod{})
}

func (r *AgentTaskReconciler) deleteWorker(ctx context.Context, task *executionv1alpha1.AgentTask, name string, obj client.Object) error {
	key := client.ObjectKey{Namespace: task.Namespace, Name: name}
	if err := r.workerReader().Get(ctx, key, obj); err != nil {
		if meta.IsNoMatchError(err) {
			return nil // Optional Sandbox CRD is absent.
		}
		return client.IgnoreNotFound(err)
	}
	if !ownsWorker(task, obj) || !obj.GetDeletionTimestamp().IsZero() {
		return nil
	}
	uid := obj.GetUID()
	return client.IgnoreNotFound(r.Delete(ctx, obj, client.Preconditions{UID: &uid}))
}

func (r *AgentTaskReconciler) reconcileSandbox(ctx context.Context, task *executionv1alpha1.AgentTask) error {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(sandbox.SandboxGVK)
	key := client.ObjectKey{Namespace: task.Namespace, Name: task.Status.PodRef.Name}
	err := r.workerReader().Get(ctx, key, obj)
	if errors.IsNotFound(err) || meta.IsNoMatchError(err) || (err == nil && !ownsWorker(task, obj)) {
		return r.updatePhaseFailure(ctx, task, "SandboxMissing", "The execution Sandbox is missing.")
	}
	if err != nil {
		return err
	}
	phase, _, err := unstructured.NestedString(obj.Object, "status", "phase")
	if err != nil {
		return err
	}
	switch executionv1alpha1.AgentTaskPhase(phase) {
	case executionv1alpha1.AgentTaskPhaseRunning:
		return r.markRunning(ctx, task)
	case executionv1alpha1.AgentTaskPhaseSucceeded:
		return r.finish(ctx, task, executionv1alpha1.AgentTaskPhaseSucceeded, "", "")
	case executionv1alpha1.AgentTaskPhaseFailed:
		return r.updatePhaseFailure(ctx, task, "SandboxFailed", "The execution Sandbox failed.")
	}
	return nil
}

func (r *AgentTaskReconciler) markRunning(ctx context.Context, task *executionv1alpha1.AgentTask) error {
	if task.Status.Phase == executionv1alpha1.AgentTaskPhaseRunning {
		return nil
	}
	task.Status.Phase = executionv1alpha1.AgentTaskPhaseRunning
	return r.Status().Update(ctx, task)
}

func (r *AgentTaskReconciler) reconcilePod(ctx context.Context, task *executionv1alpha1.AgentTask) error {
	pod := &corev1.Pod{}
	key := client.ObjectKey{Namespace: task.Namespace, Name: task.Status.PodRef.Name}
	err := r.workerReader().Get(ctx, key, pod)
	if errors.IsNotFound(err) || (err == nil && !ownsWorker(task, pod)) {
		return r.updatePhaseFailure(ctx, task, string(executionv1alpha1.AgentTaskReasonPodMissing), "The execution Pod is missing.")
	}
	if err != nil {
		return err
	}

	// Older Pods may keep running a sidecar after the task container has exited.
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != containerTaskName {
			continue
		}
		if wait := status.State.Waiting; wait != nil && (wait.Reason == "ImagePullBackOff" || wait.Reason == "ErrImagePull") {
			return r.updatePhaseFailure(ctx, task, string(executionv1alpha1.AgentTaskReasonImagePullFailed),
				fmt.Sprintf("Failed to pull image %s: %s", status.Image, wait.Message))
		}
		if term := status.State.Terminated; term != nil {
			task.Status.ExitCode = term.ExitCode
			if term.ExitCode != 0 || pod.Status.Phase == corev1.PodFailed {
				message := term.Message
				if message == "" {
					message = fmt.Sprintf("Task exited with code %d (%s)", term.ExitCode, term.Reason)
				}
				return r.updatePhaseFailure(ctx, task, string(executionv1alpha1.AgentTaskReasonPodFailed), message)
			}
			if term.Message != "" {
				task.Status.Result = &executionv1alpha1.ExecutionResult{JSON: term.Message}
			}
			return r.finish(ctx, task, executionv1alpha1.AgentTaskPhaseSucceeded, "", "")
		}
	}
	switch pod.Status.Phase {
	case corev1.PodRunning:
		return r.markRunning(ctx, task)
	case corev1.PodSucceeded:
		return r.finish(ctx, task, executionv1alpha1.AgentTaskPhaseSucceeded, "", "")
	case corev1.PodFailed:
		return r.updatePhaseFailure(ctx, task, string(executionv1alpha1.AgentTaskReasonPodFailed), "The execution Pod failed.")
	}
	return nil
}

func (r *AgentTaskReconciler) updatePhaseFailure(ctx context.Context, task *executionv1alpha1.AgentTask, reason, message string) error {
	return r.finish(ctx, task, executionv1alpha1.AgentTaskPhaseFailed, reason, message)
}

func (r *AgentTaskReconciler) finish(ctx context.Context, task *executionv1alpha1.AgentTask, phase executionv1alpha1.AgentTaskPhase, reason, message string) error {
	now := metav1.Now()
	task.Status.Phase = phase
	task.Status.CompletionTime = &now
	task.Status.Reason = reason
	task.Status.Message = message
	if err := r.Status().Update(ctx, task); err != nil {
		return err
	}

	// Only count a transition after the API server accepts the status update.
	if phase == executionv1alpha1.AgentTaskPhaseSucceeded {
		reason = task.Status.PodRef.Kind + "Succeeded"
	}
	tasksTotal.WithLabelValues(string(phase), reason).Inc()
	if task.Status.StartTime != nil {
		taskDuration.WithLabelValues(string(phase)).Observe(now.Sub(task.Status.StartTime.Time).Seconds())
	}
	return nil
}

func (r *AgentTaskReconciler) resolveRuntimeProfile(ctx context.Context, profile string, backend string, namespace string) (string, error) {
	cm := &corev1.ConfigMap{}
	err := r.Get(ctx, types.NamespacedName{Name: "agenttask-runtime-profiles", Namespace: namespace}, cm)
	if err == nil {
		// ConfigMap exists
		key := profile
		if backend == backendSandbox {
			key = profile + "-sandbox"
		}

		if val, ok := cm.Data[key]; ok {
			return val, nil
		}
	}

	if err != nil && !errors.IsNotFound(err) {
		return "", err
	}
	switch profile {
	case "python3.11", "python3.10":
		version := profile[len("python"):]
		if backend == backendSandbox {
			return "agent-sandbox-python:" + version, nil
		}
		return "python:" + version + "-slim", nil
	default:
		return "", errors.NewBadRequest(fmt.Sprintf("unknown runtime profile: %s", profile))
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *AgentTaskReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	return ctrl.NewControllerManagedBy(mgr).
		For(&executionv1alpha1.AgentTask{}).
		Owns(&corev1.Pod{}).
		Named("agenttask").
		Complete(r)
}
