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

package v1

import (
	"fmt"
	"strings"
)

// Experiment names become parts of other names. The experiment Service is
// named <name>-svc, and a Service name is at most 63 characters. A
// StatefulSet's pods add an ordinal and its revisions add a hash to its name,
// and those must fit in 63 characters too.
const (
	MaxNameLength            = 59
	MaxStatefulSetNameLength = 52
)

// NameTooLong returns why name is too long for an experiment of the given
// workload type, or "" when it fits.
func NameTooLong(name string, workload WorkloadType) string {
	limit, why := MaxNameLength, "the experiment Service <name>-svc would exceed 63 characters"
	if workload == WorkloadTypeStatefulSet {
		limit, why = MaxStatefulSetNameLength,
			"the StatefulSet's pod and revision names would exceed 63 characters"
	}
	if len(name) <= limit {
		return ""
	}
	return fmt.Sprintf("metadata.name is %d characters, above the limit of %d for a %s: %s",
		len(name), limit, workload, why)
}

// TTLInvalid returns why spec.ttl is not a positive duration, or "" when it
// is one or is unset. An unparseable TTL would never expire, and a negative
// one would disable the experiment at once.
func TTLInvalid(spec *ExperimentSpec) string {
	if spec.TTL == nil {
		return ""
	}
	d, err := ParseTTL(*spec.TTL)
	if err != nil {
		return fmt.Sprintf("spec.ttl %q is not a duration such as 7d, 48h or 1h30m: %v", *spec.TTL, err)
	}
	if d <= 0 {
		return fmt.Sprintf("spec.ttl %q must be positive", *spec.TTL)
	}
	return ""
}

// RepositoryMatches reports whether a git event from the repository fullName,
// such as "owner/name", applies to the experiment. An experiment without
// spec.repository takes events from any repository. The comparison ignores
// case, a URL's scheme and host, and a trailing ".git".
func RepositoryMatches(spec *ExperimentSpec, fullName string) bool {
	if spec.Repository == nil || *spec.Repository == "" {
		return true
	}
	return NormalizeRepository(*spec.Repository) == NormalizeRepository(fullName)
}

// NormalizeRepository reduces a repository reference to a lowercase
// "owner/name" path. It accepts "owner/name", "https://host/owner/name" and
// "git@host:owner/name.git".
func NormalizeRepository(repo string) string {
	s := strings.ToLower(strings.TrimSpace(repo))
	if _, rest, ok := strings.Cut(s, "://"); ok {
		_, s, _ = strings.Cut(rest, "/")
	} else if strings.HasPrefix(s, "git@") {
		_, s, _ = strings.Cut(s, ":")
	}
	s = strings.Trim(s, "/")
	return strings.TrimSuffix(s, ".git")
}
