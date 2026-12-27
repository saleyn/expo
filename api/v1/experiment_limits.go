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
	"regexp"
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

// validName matches a name that every object of an experiment can carry. The
// Experiment itself may have dots in its name, but a Service may not.
var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// NameInvalid returns why name cannot be the name of an experiment, or "" when
// it can. NameTooLong checks its length.
func NameInvalid(name string) string {
	if validName.MatchString(name) {
		return ""
	}
	return fmt.Sprintf("metadata.name %q must hold only lowercase letters, digits and '-', "+
		"and start and end with a letter or digit", name)
}

var (
	notNameChars = regexp.MustCompile(`[^a-z0-9-]+`)
	notTagChars  = regexp.MustCompile(`[^A-Za-z0-9_.-]`)
)

// ShortNameFromBranch derives the short experiment name from a Git branch:
// feature/ is dropped, letters become lowercase, and each run of other
// characters that a Kubernetes name cannot hold becomes "-", so
// feature/JIRA-12_fix gives jira-12-fix. The Helm chart uses the same rule. It
// returns "" for a branch without a letter or digit.
func ShortNameFromBranch(branch string) string {
	name := strings.ToLower(strings.TrimPrefix(branch, "feature/"))
	return strings.Trim(notNameChars.ReplaceAllString(name, "-"), "-")
}

// maxImageTagLength is the longest tag that image registries accept.
const maxImageTagLength = 128

// ImageTagFromBranch derives the image tag of a Git branch: each character that
// a tag cannot hold, such as "/", becomes "-", the leading "-" and "." that a
// tag cannot start with are dropped, and the rest is cut to the longest tag
// allowed. The Helm chart uses the same rule.
func ImageTagFromBranch(branch string) string {
	tag := strings.TrimLeft(notTagChars.ReplaceAllString(branch, "-"), "-.")
	if len(tag) > maxImageTagLength {
		tag = tag[:maxImageTagLength]
	}
	return tag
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
