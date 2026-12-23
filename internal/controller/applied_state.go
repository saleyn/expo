/*
Copyright (c) 2026 Serge Aleynikov.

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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// appliedState is what the controller last applied to one owned object: the
// hash of the applied configuration, and the object's resourceVersion right
// after the apply.
type appliedState struct {
	hash            string
	resourceVersion string
}

// appliedTracker remembers the last apply of each owned object, so a pass can
// skip an apply that would change nothing. Any write to the object, including
// someone else editing it, changes its resourceVersion, so a mismatch makes the
// controller apply again and correct the drift. The state is in memory only:
// after a restart, the first pass applies every object once.
type appliedTracker struct {
	mu     sync.Mutex
	states map[string]appliedState
}

// appliedKey identifies an owned object, prefixed by its Experiment so that
// forget can drop all of an Experiment's entries at once.
func appliedKey(exp types.NamespacedName, gvk schema.GroupVersionKind, name string) string {
	return exp.Namespace + "/" + exp.Name + "/" + gvk.GroupKind().String() + "/" + name
}

func (t *appliedTracker) get(key string) (appliedState, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state, ok := t.states[key]
	return state, ok
}

func (t *appliedTracker) set(key string, state appliedState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.states == nil {
		t.states = make(map[string]appliedState)
	}
	t.states[key] = state
}

// forget drops the entries of every object owned by the Experiment.
func (t *appliedTracker) forget(exp types.NamespacedName) {
	prefix := exp.Namespace + "/" + exp.Name + "/"
	t.mu.Lock()
	defer t.mu.Unlock()
	for key := range t.states {
		if strings.HasPrefix(key, prefix) {
			delete(t.states, key)
		}
	}
}

// hashApplied returns a stable hash of an applied configuration. encoding/json
// sorts map keys, so equal configurations always hash the same.
func hashApplied(content map[string]any) (string, error) {
	data, err := json.Marshal(content)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
