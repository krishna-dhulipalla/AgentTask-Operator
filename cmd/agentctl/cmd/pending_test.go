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

package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	executionv1alpha1 "agenttask.io/operator/api/v1alpha1"
)

func TestPendingTask(t *testing.T) {
	previous := k8sClient
	t.Cleanup(func() { k8sClient = previous })
	task := &executionv1alpha1.AgentTask{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: rootNamespace}}
	k8sClient = fake.NewClientBuilder().WithScheme(scheme).WithObjects(task).Build()
	for _, command := range []*cobra.Command{listCmd, describeCmd} {
		var out bytes.Buffer
		arg := &cobra.Command{}
		arg.SetOut(&out)
		if err := command.RunE(arg, []string{task.Name}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "Exit Code") ||
			!strings.Contains(out.String(), "Pending") || !strings.Contains(out.String(), task.Name) {
			t.Fatalf("unexpected %s output: %q", command.Name(), out.String())
		}
	}
	err := logsCmd.RunE(logsCmd, []string{task.Name})
	if err == nil || !strings.Contains(err.Error(), "no pod assigned") {
		t.Fatalf("expected a missing Pod message, got %v", err)
	}
}
