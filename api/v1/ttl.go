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

package v1

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

// ParseTTL parses spec.ttl, such as "7d", "48h", "30m" or "60s". A number
// (decimals allowed) followed by d, h, m or s is multiplied out here; anything
// else, such as "1h30m" or "500ms", goes to time.ParseDuration. The controller
// and the CLI's lint both use it, so they accept the same values.
func ParseTTL(s string) (time.Duration, error) {
	if s == "" {
		return 0, fmt.Errorf("empty duration string")
	}

	var unit time.Duration
	switch s[len(s)-1] {
	case 'd':
		unit = 24 * time.Hour
	case 'h':
		unit = time.Hour
	case 'm':
		unit = time.Minute
	case 's':
		unit = time.Second
	default:
		return time.ParseDuration(s)
	}

	n, err := strconv.ParseFloat(s[:len(s)-1], 64)
	if err != nil {
		// Compound forms such as "1h30m" end in a unit but are not one number.
		return time.ParseDuration(s)
	}
	total := n * float64(unit)
	if math.IsNaN(total) || math.Abs(total) > math.MaxInt64 {
		return 0, fmt.Errorf("duration %q is out of range", s)
	}
	return time.Duration(total), nil
}
