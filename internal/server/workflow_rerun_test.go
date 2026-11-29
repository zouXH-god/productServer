package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

const rerunSnapshot = `{"nodes":[{"id":"split","type":"string_split","config":{"value":"a,b","delimiter":","}}],"edges":[]}`

func TestRerunPreservesWorkflowSnapshotAndRelease(t *testing.T) {
	for _, projectType := range []string{"artifact", "scheduled"} {
		t.Run(projectType, func(t *testing.T) {
			a, _ := testApp(t)
			jwt := loginToken(t, a)
			headers := map[string]string{"Authorization": "Bearer " + jwt, "Content-Type": "application/json"}
			w := request(t, a, "POST", "/api/projects", bytes.NewBufferString(fmt.Sprintf(`{"name":"rerun","type":%q}`, projectType)), headers)
			var project Project
			if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &project) != nil {
				t.Fatal(w.Body.String())
			}
			workflow := Workflow{ProjectID: project.ID, Name: "edited workflow", Definition: `{"nodes":[{"id":"new","type":"string_split"}],"edges":[]}`}
			if err := a.db.Create(&workflow).Error; err != nil {
				t.Fatal(err)
			}
			var release Release
			if projectType == "artifact" {
				release = Release{ProjectID: project.ID, Version: "v1"}
				if err := a.db.Create(&release).Error; err != nil {
					t.Fatal(err)
				}
				if err := a.db.Create(&Release{ProjectID: project.ID, Version: "v2"}).Error; err != nil {
					t.Fatal(err)
				}
			}
			for _, status := range []string{"failed", "succeeded", "cancelled"} {
				finished := time.Now()
				original := WorkflowRun{ProjectID: project.ID, WorkflowID: workflow.ID, ReleaseID: release.ID, Snapshot: rerunSnapshot, Status: status, TriggerSource: "schedule", ScheduledFor: &finished, AllowParallel: true, CancelRequested: true, WorkerID: "old-worker", ErrorSummary: "old error", StartedAt: &finished, FinishedAt: &finished, LogBytes: 123}
				if err := a.db.Create(&original).Error; err != nil {
					t.Fatal(err)
				}
				if err := a.db.Create(&WorkflowNodeRun{RunID: original.ID, NodeKey: "split", Status: "failed", Attempts: 2}).Error; err != nil {
					t.Fatal(err)
				}
				path := fmt.Sprintf("/api/projects/%d/runs/%d/rerun", project.ID, original.ID)
				w = request(t, a, "POST", path, nil, headers)
				var response WorkflowRun
				if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
					t.Fatalf("rerun: %d %s", w.Code, w.Body.String())
				}
				var created WorkflowRun
				if err := a.db.Preload("Nodes").First(&created, response.ID).Error; err != nil {
					t.Fatal(err)
				}
				if created.ID == original.ID || created.Status != "queued" || created.ProjectID != project.ID || created.WorkflowID != workflow.ID || created.ReleaseID != release.ID || created.Snapshot != rerunSnapshot || created.TriggerSource != "manual" {
					t.Fatalf("wrong rerun: %+v", created)
				}
				if created.CancelRequested || created.WorkerID != "" || created.ErrorSummary != "" || created.ScheduledFor != nil || created.StartedAt != nil || created.FinishedAt != nil || created.LogBytes != 0 || len(created.Nodes) != 0 || created.AllowParallel || created.LogPath == "" {
					t.Fatalf("rerun copied execution state: %+v", created)
				}
				var unchanged WorkflowRun
				a.db.First(&unchanged, original.ID)
				if unchanged.Status != status || unchanged.ErrorSummary != "old error" || unchanged.LogBytes != 123 {
					t.Fatal("original run modified")
				}
			}
		})
	}
}

func TestRerunRejectsUnavailableResourcesAndActiveRuns(t *testing.T) {
	a, _ := testApp(t)
	jwt := loginToken(t, a)
	pid, _ := createProjectAndToken(t, a, jwt)
	headers := map[string]string{"Authorization": "Bearer " + jwt}
	workflow := Workflow{ProjectID: pid, Name: "flow", Definition: rerunSnapshot}
	release := Release{ProjectID: pid, Version: "v1"}
	a.db.Create(&workflow)
	a.db.Create(&release)
	original := WorkflowRun{ProjectID: pid, WorkflowID: workflow.ID, ReleaseID: release.ID, Snapshot: rerunSnapshot, Status: "failed"}
	a.db.Create(&original)
	path := fmt.Sprintf("/api/projects/%d/runs/%d/rerun", pid, original.ID)
	for _, status := range []string{"queued", "running"} {
		a.db.Model(&original).Update("status", status)
		if w := request(t, a, "POST", path, nil, headers); w.Code != 409 {
			t.Fatalf("reran %s: %d %s", status, w.Code, w.Body.String())
		}
	}
	a.db.Model(&original).Updates(map[string]any{"status": "failed", "snapshot": "invalid"})
	if w := request(t, a, "POST", path, nil, headers); w.Code != 409 {
		t.Fatalf("invalid snapshot: %d", w.Code)
	}
	a.db.Model(&original).Update("snapshot", rerunSnapshot)
	a.db.Delete(&release)
	if w := request(t, a, "POST", path, nil, headers); w.Code != 404 {
		t.Fatalf("deleted release: %d", w.Code)
	}
	a.db.Delete(&workflow)
	if w := request(t, a, "POST", path, nil, headers); w.Code != 404 {
		t.Fatalf("deleted workflow: %d", w.Code)
	}
	if w := request(t, a, "POST", fmt.Sprintf("/api/projects/%d/runs/9999/rerun", pid), nil, headers); w.Code != 404 {
		t.Fatalf("missing run: %d", w.Code)
	}
	var count int64
	a.db.Model(&WorkflowRun{}).Count(&count)
	if count != 1 {
		t.Fatalf("failed requests created %d extra runs", count-1)
	}
}

func TestRerunEnforcesProjectPermissions(t *testing.T) {
	a, _ := testApp(t)
	ownerJWT := loginToken(t, a)
	pid, _ := createProjectAndToken(t, a, ownerJWT)
	w := request(t, a, "POST", "/api/auth/register", bytes.NewBufferString(`{"username":"member","password":"password123"}`), map[string]string{"Content-Type": "application/json"})
	if w.Code != 201 {
		t.Fatal(w.Body.String())
	}
	memberJWT := loginAs(t, a, "member", "password123")
	var member User
	a.db.Where("username = ?", "member").First(&member)
	workflow := Workflow{ProjectID: pid, Name: "flow", Definition: rerunSnapshot}
	release := Release{ProjectID: pid, Version: "v1"}
	a.db.Create(&workflow)
	a.db.Create(&release)
	original := WorkflowRun{ProjectID: pid, WorkflowID: workflow.ID, ReleaseID: release.ID, Status: "failed", Snapshot: rerunSnapshot}
	a.db.Create(&original)
	path := fmt.Sprintf("/api/projects/%d/runs/%d/rerun", pid, original.ID)
	headers := map[string]string{"Authorization": "Bearer " + memberJWT}
	if w = request(t, a, "POST", path, nil, nil); w.Code != 401 {
		t.Fatalf("anonymous rerun: %d", w.Code)
	}
	for _, tc := range []struct {
		role string
		code int
	}{{"outsider", 404}, {"viewer", 403}, {"developer", 201}, {"admin", 201}} {
		a.db.Where("project_id = ? AND user_id = ?", pid, member.ID).Delete(&ProjectMember{})
		if tc.role != "outsider" {
			if err := a.db.Create(&ProjectMember{ProjectID: pid, UserID: member.ID, Role: tc.role}).Error; err != nil {
				t.Fatal(err)
			}
		}
		if w = request(t, a, "POST", path, nil, headers); w.Code != tc.code {
			t.Fatalf("role %s: %d %s", tc.role, w.Code, w.Body.String())
		}
	}
	other := Project{UserID: member.ID, Name: "other", Type: "artifact"}
	a.db.Create(&other)
	a.db.Create(&ProjectMember{ProjectID: other.ID, UserID: member.ID, Role: "owner"})
	if w = request(t, a, "POST", fmt.Sprintf("/api/projects/%d/runs/%d/rerun", other.ID, original.ID), nil, headers); w.Code != 404 {
		t.Fatalf("cross-project rerun: %d", w.Code)
	}
}
