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

package cmd

import (
	"testing"
	"time"
)

func TestHumanAge(t *testing.T) {
	cases := map[time.Duration]string{
		40 * time.Second:           "40s",
		0:                          "0s",
		12 * time.Minute:           "12m",
		5 * time.Hour:              "5h",
		3*24*time.Hour + time.Hour: "3d",
		59 * time.Minute:           "59m",
	}
	for in, want := range cases {
		if got := humanAge(in); got != want {
			t.Errorf("humanAge(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestYesNo(t *testing.T) {
	if yesNo(true) != "yes" || yesNo(false) != "no" {
		t.Errorf("yesNo returned unexpected values")
	}
}

func TestCmpBool(t *testing.T) {
	if cmpBool(false, true) != -1 || cmpBool(true, false) != 1 || cmpBool(true, true) != 0 || cmpBool(false, false) != 0 {
		t.Errorf("cmpBool ordering is wrong")
	}
}
