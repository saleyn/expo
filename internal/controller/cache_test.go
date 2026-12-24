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

package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/labels"
)

var _ = Describe("Cache options", func() {
	It("should scope every owned type to objects with the experiment label", func() {
		opts := CacheOptions()
		Expect(opts.ByObject).To(HaveLen(5))

		labelled := labels.Set{experimentLabelKey: labelValueTrue}
		unlabelled := labels.Set{testLabelKey: "web"}
		for obj, byObject := range opts.ByObject {
			Expect(byObject.Label).NotTo(BeNil(), "%T has no label selector", obj)
			Expect(byObject.Label.Matches(labelled)).To(BeTrue(), "%T should cache experiment objects", obj)
			Expect(byObject.Label.Matches(unlabelled)).To(BeFalse(), "%T should not cache other objects", obj)
		}
	})
})
