/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License"); you may not use
this file except in compliance with the License. You may obtain a copy of the
License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software distributed
under the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR
CONDITIONS OF ANY KIND, either express or implied. See the License for the
specific language governing permissions and limitations under the License.
*/

package cmd

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"sigs.k8s.io/yaml"
)

const (
	globalsDirName  = "config"
	globalsFileName = "globals.yaml"

	keyGlobals     = "globals"
	keyExperiments = "experiments"
	keyName        = "name"
	keyBranch      = "branch"
	keyMode        = "mode"
	keyReplicas    = "replicas"
)

// chartOnlyGlobals are globals keys that only the Helm chart reads. expo apply
// and expo lint ignore them, so one shared globals file can serve both.
var chartOnlyGlobals = map[string]bool{
	"registry":         true,
	"defaultReplicas":  true,
	"containerPort":    true,
	"ingressClassName": true,
	"ingressPaths":     true,
}

// identityKeys belong to one experiment, so globals cannot set them: its name and
// branch, and selectByHeader, which each experiment allows for itself.
var identityKeys = map[string]bool{keyName: true, keyBranch: true, "selectByHeader": true}

// findGlobalsFile returns the config/globals.yaml nearest to the experiment
// file. It walks up from the file's directory, or from the working directory
// when the file is stdin ("-"). It returns "" when no file is found.
func findGlobalsFile(expPath string) (string, error) {
	start := expPath
	if expPath == "-" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		start = wd
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	dir := abs
	if expPath != "-" {
		dir = filepath.Dir(abs)
	}
	for {
		candidate := filepath.Join(dir, globalsDirName, globalsFileName)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// resolveGlobals returns the globals for an experiment file. An explicit path
// wins; otherwise the nearest config/globals.yaml is used. It returns nil when
// there is none.
func resolveGlobals(flagPath, expPath string) (map[string]any, error) {
	path := flagPath
	if path == "" {
		found, err := findGlobalsFile(expPath)
		if err != nil {
			return nil, err
		}
		path = found
	}
	if path == "" {
		return nil, nil
	}
	return loadGlobalsFile(path)
}

// loadGlobalsFile reads a globals file, which has one top-level key: globals.
func loadGlobalsFile(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var top map[string]any
	if err := yaml.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("%s: failed to parse: %w", path, err)
	}
	for key := range top {
		if key != keyGlobals {
			return nil, fmt.Errorf("%s: unknown top-level key %q; a globals file holds only globals", path, key)
		}
	}
	globals, err := globalsFromTop(top)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return globals, nil
}

// globalsFromTop returns the globals block of a decoded file, or nil when the
// file has none.
func globalsFromTop(top map[string]any) (map[string]any, error) {
	raw, ok := top[keyGlobals]
	if !ok || raw == nil {
		return nil, nil
	}
	globals, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("globals must be a map")
	}
	for key := range identityKeys {
		if _, ok := globals[key]; ok {
			return nil, fmt.Errorf("globals cannot set %q; set it on each experiment", key)
		}
	}
	return globals, nil
}

// mergeDefaults layers a file's globals over the config globals. A key in the
// file replaces the same key from config; keys are not merged deeply.
func mergeDefaults(configGlobals, fileGlobals map[string]any) map[string]any {
	merged := make(map[string]any, len(configGlobals)+len(fileGlobals))
	maps.Copy(merged, configGlobals)
	maps.Copy(merged, fileGlobals)
	return merged
}

// mergeEntry returns the defaults with the entry's keys applied on top. An
// entry key replaces the default with the same name.
func mergeEntry(defaults, entry map[string]any) map[string]any {
	merged := make(map[string]any, len(defaults)+len(entry))
	maps.Copy(merged, defaults)
	maps.Copy(merged, entry)
	return merged
}

// withoutChartOnly returns a copy of m without the keys that only the chart reads.
func withoutChartOnly(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if !chartOnlyGlobals[k] {
			out[k] = v
		}
	}
	return out
}
