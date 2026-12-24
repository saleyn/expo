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

package webhook

const (
	checkoutBranch = "feature/checkout-v2"
	mainBranch     = "main"
	wildcardBranch = "feature/*"

	testValidationPassed     = "Validation passed"
	testNamespace            = "default"
	testBranch               = "feature/test"
	testExperimentName       = "experiment-dyn-test"
	testStagingEU            = "staging-eu"
	testRepo                 = "mycompany/api"
	testPushEvent            = "push"
	testPREvent              = "pull_request"
	testGitLabPushHook       = "Push Hook"
	testGitLabMRHook         = "Merge Request Hook"
	testNameMethodNotAllowed = "method not allowed"
	testNameNoHandler        = "no handler registered"
	testNameInvalidPushBody  = "invalid push body"
	testNamePushHandlerError = "push handler error"
	testExpA                 = "experiment-dyn-a"
)
