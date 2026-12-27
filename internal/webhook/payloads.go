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

import (
	"encoding/json"
	"strings"
)

// Each provider sends its own payload. The decoders below turn them into a
// PushEvent or a PullRequestEvent, so the handler sees one shape.

// zeroSHA is the commit a push names as "after" when it deletes the ref.
const zeroSHA = "0000000000000000000000000000000000000000"

// gitea event names that GitHub does not use.
const (
	giteaEventDelete = "delete"
	refTypeBranch    = "branch"
)

// GitLab merge request actions.
const (
	gitlabActionMerge = "merge"
	gitlabActionClose = "close"
)

// decodeGitHubPush decodes a GitHub or Gitea push event. GitHub marks a branch
// deletion with deleted: true; both mark it with an all-zero "after" commit.
func decodeGitHubPush(body []byte) (*PushEvent, error) {
	var event PushEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return nil, err
	}
	event.Deleted = event.Deleted || event.After == zeroSHA
	return &event, nil
}

// decodeGitHubPullRequest decodes a GitHub or Gitea pull request event. Both
// report a merge as action closed with pull_request.merged true, and both name
// the repository of the branch in pull_request.head.repo. That is null once the
// repository is deleted, which only a fork's can be when the pull request's own
// repository sends the event.
func decodeGitHubPullRequest(body []byte) (*PullRequestEvent, error) {
	var event PullRequestEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return nil, err
	}
	var source struct {
		PullRequest struct {
			Head struct {
				Repo json.RawMessage `json:"repo"`
			} `json:"head"`
		} `json:"pull_request"`
	}
	if err := json.Unmarshal(body, &source); err != nil {
		return nil, err
	}
	if raw := source.PullRequest.Head.Repo; len(raw) > 0 {
		var repo *Repository
		if err := json.Unmarshal(raw, &repo); err != nil {
			return nil, err
		}
		event.PullRequest.FromFork = repo == nil ||
			!strings.EqualFold(repo.FullName, event.Repository.FullName)
	}
	return &event, nil
}

// gitlabProject is the project of a GitLab event.
type gitlabProject struct {
	PathWithNamespace string `json:"path_with_namespace"`
	Name              string `json:"name"`
	WebURL            string `json:"web_url"`
}

func (p gitlabProject) repository() Repository {
	return Repository{Name: p.Name, FullName: p.PathWithNamespace, HTMLURL: p.WebURL}
}

// decodeGitLabPush decodes a GitLab Push Hook. GitLab sends no deleted flag:
// a deleted branch has an all-zero "after" commit.
func decodeGitLabPush(body []byte) (*PushEvent, error) {
	var payload struct {
		Ref     string        `json:"ref"`
		After   string        `json:"after"`
		Project gitlabProject `json:"project"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	return &PushEvent{
		Repository: payload.Project.repository(),
		Ref:        payload.Ref,
		After:      payload.After,
		Deleted:    payload.After == zeroSHA,
	}, nil
}

// decodeGitLabMergeRequest decodes a GitLab Merge Request Hook, whose fields
// are under object_attributes. A merge becomes action closed with merged set,
// and a close without merge becomes action closed alone. A merge request from a
// fork has a source project other than its target.
func decodeGitLabMergeRequest(body []byte) (*PullRequestEvent, error) {
	var payload struct {
		Project          gitlabProject `json:"project"`
		ObjectAttributes struct {
			Action       string `json:"action"`
			State        string `json:"state"`
			SourceBranch string `json:"source_branch"`
			SourceID     int64  `json:"source_project_id"`
			TargetID     int64  `json:"target_project_id"`
		} `json:"object_attributes"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	attrs := payload.ObjectAttributes
	action := attrs.Action
	if action == gitlabActionMerge || action == gitlabActionClose {
		action = actionClosed
	}
	return &PullRequestEvent{
		Repository: payload.Project.repository(),
		Action:     action,
		PullRequest: PullRequest{
			Head:     Branch{Ref: attrs.SourceBranch},
			State:    attrs.State,
			Merged:   attrs.Action == gitlabActionMerge,
			FromFork: attrs.SourceID != attrs.TargetID,
		},
	}, nil
}

// decodeGiteaDelete decodes a Gitea delete event, which Gitea sends for a
// deleted branch or tag. A deleted branch becomes a deleting push of its ref;
// a tag gives nil.
func decodeGiteaDelete(body []byte) (*PushEvent, error) {
	var payload struct {
		Ref        string     `json:"ref"`
		RefType    string     `json:"ref_type"`
		Repository Repository `json:"repository"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload.RefType != refTypeBranch {
		return nil, nil
	}
	ref := payload.Ref
	if !strings.HasPrefix(ref, "refs/") {
		ref = "refs/heads/" + ref
	}
	return &PushEvent{Repository: payload.Repository, Ref: ref, Deleted: true}, nil
}
