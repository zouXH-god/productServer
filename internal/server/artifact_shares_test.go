package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestArtifactShareVersionsAndRevocation(t *testing.T) {
	a, _ := testApp(t)
	jwt := loginToken(t, a)
	pid, token := createProjectAndToken(t, a, jwt)
	endpoint := fmt.Sprintf("/api/projects/%d/shares", pid)
	headers := map[string]string{"Authorization": "Bearer " + jwt, "Content-Type": "application/json"}
	upload := func(version, content string, includeFile bool) {
		t.Helper()
		files := map[string]string{"other.txt": "private"}
		if includeFile {
			files["app.zip"] = zipData(t, map[string]string{"dist/安装 包.txt": content})
		}
		body, ct := uploadBody(t, version, files)
		w := request(t, a, "POST", "/api/upload", body, map[string]string{"Authorization": "Bearer " + token, "Content-Type": ct})
		if w.Code != 201 {
			t.Fatalf("upload: %d %s", w.Code, w.Body.String())
		}
	}
	create := func(version string) artifactShareResponse {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"file": "dist/安装 包.txt", "version": version})
		w := request(t, a, "POST", endpoint, bytes.NewReader(body), headers)
		if w.Code != 201 {
			t.Fatalf("create: %d %s", w.Code, w.Body.String())
		}
		var share artifactShareResponse
		if err := json.Unmarshal(w.Body.Bytes(), &share); err != nil || share.URL == "" {
			t.Fatalf("share response: %s (%v)", w.Body.String(), err)
		}
		return share
	}
	download := func(path, content string, status int) {
		t.Helper()
		w := request(t, a, "GET", path, nil, nil)
		if w.Code != status || status == 200 && w.Body.String() != content {
			t.Fatalf("download %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	w := request(t, a, "GET", endpoint, nil, headers)
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatalf("empty list: %d %s", w.Code, w.Body.String())
	}
	upload("release/v1", "old", true)
	latest, pinned := create(""), create("release/v1")
	download(latest.URL, "old", 200)
	upload("v2", "new", true)
	download(latest.URL, "new", 200)
	download(pinned.URL, "old", 200)
	download(latest.URL+"?version="+url.QueryEscape("release/v1"), "old", 200)
	download(pinned.URL+"?version=latest", "new", 200)
	// A query cannot change the file or project that the link grants access to.
	download(latest.URL+"?file=other.txt&project_id=999", "new", 200)
	download(latest.URL+"?version=missing", "", 404)
	w = request(t, a, "GET", endpoint, nil, headers)
	var shares []artifactShareResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &shares) != nil || len(shares) != 2 {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	var accesses int64
	if err := a.db.Model(&ArtifactAccessLog{}).Where("project_id = ? AND access_method = ?", pid, "file_share").Count(&accesses).Error; err != nil || accesses != 6 {
		t.Fatalf("share access logs: %d (%v)", accesses, err)
	}
	upload("v3", "", false)
	download(latest.URL, "", 404) // Never fall back to an older release that has the file.
	download(latest.URL+"?version=v2", "new", 200)
	if w = request(t, a, "DELETE", endpoint+"/"+latest.ID, nil, headers); w.Code != 204 {
		t.Fatalf("delete share: %d %s", w.Code, w.Body.String())
	}
	download(latest.URL, "", 404)
	if w = request(t, a, "DELETE", fmt.Sprintf("/api/projects/%d", pid), nil, headers); w.Code != 204 {
		t.Fatalf("delete project: %d %s", w.Code, w.Body.String())
	}
	download(pinned.URL, "", 404)
	var count int64
	a.db.Model(&ArtifactShare{}).Where("project_id = ?", pid).Count(&count)
	if count != 0 {
		t.Fatalf("project deletion left %d shares", count)
	}
}

func TestArtifactShareValidationAndMissingStorage(t *testing.T) {
	a, cfg := testApp(t)
	jwt := loginToken(t, a)
	pid, token := createProjectAndToken(t, a, jwt)
	endpoint := fmt.Sprintf("/api/projects/%d/shares", pid)
	headers := map[string]string{"Authorization": "Bearer " + jwt, "Content-Type": "application/json"}
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{}`, 400}, {`{"file":" "}`, 400}, {`{"file":4}`, 400},
		{`{"file":"a.txt"}`, 404},
	} {
		w := request(t, a, "POST", endpoint, bytes.NewBufferString(tc.body), headers)
		if w.Code != tc.code {
			t.Fatalf("body %s: %d %s", tc.body, w.Code, w.Body.String())
		}
	}
	body, ct := uploadBody(t, "v1", map[string]string{"a.txt": "hello"})
	if w := request(t, a, "POST", "/api/upload", body, map[string]string{"Authorization": "Bearer " + token, "Content-Type": ct}); w.Code != 201 {
		t.Fatal(w.Body.String())
	}
	for _, body := range []string{`{"file":"missing.txt"}`, `{"file":"../a.txt"}`, `{"file":"a.txt","version":"missing"}`} {
		if w := request(t, a, "POST", endpoint, bytes.NewBufferString(body), headers); w.Code != 404 {
			t.Fatalf("invalid target: %d %s", w.Code, w.Body.String())
		}
	}
	w := request(t, a, "POST", endpoint, bytes.NewBufferString(`{"file":"a.txt","version":"latest"}`), headers)
	var share artifactShareResponse
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &share) != nil || share.Version != "" {
		t.Fatalf("latest alias: %d %s", w.Code, w.Body.String())
	}
	var file ArtifactFile
	if err := a.db.First(&file).Error; err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.StorageDir, itoa(pid), itoa(file.ReleaseID), file.StoredName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if w = request(t, a, "GET", share.URL, nil, nil); w.Code != 404 {
		t.Fatalf("missing storage download: %d", w.Code)
	}
	if w = request(t, a, "POST", endpoint, bytes.NewBufferString(`{"file":"a.txt"}`), headers); w.Code != 404 {
		t.Fatalf("missing storage creation: %d", w.Code)
	}
	var count int64
	a.db.Model(&ArtifactShare{}).Count(&count)
	if count != 1 {
		t.Fatalf("failed requests persisted shares: %d", count)
	}
}

func TestArtifactSharePermissions(t *testing.T) {
	a, _ := testApp(t)
	jwt := loginToken(t, a)
	pid, token := createProjectAndToken(t, a, jwt)
	endpoint := fmt.Sprintf("/api/projects/%d/shares", pid)
	headers := map[string]string{"Authorization": "Bearer " + jwt, "Content-Type": "application/json"}
	w := request(t, a, "POST", "/api/auth/register", bytes.NewBufferString(`{"username":"reader","password":"password123"}`), map[string]string{"Content-Type": "application/json"})
	if w.Code != 201 {
		t.Fatal(w.Body.String())
	}
	readerJWT := loginAs(t, a, "reader", "password123")
	for _, role := range []string{"outsider", "viewer", "developer"} {
		if role != "outsider" {
			var user User
			a.db.Where("username = ?", "reader").First(&user)
			a.db.Where("project_id = ? AND user_id = ?", pid, user.ID).Delete(&ProjectMember{})
			if err := a.db.Create(&ProjectMember{ProjectID: pid, UserID: user.ID, Role: role}).Error; err != nil {
				t.Fatal(err)
			}
		}
		for _, method := range []string{"GET", "POST", "DELETE"} {
			path := endpoint
			if method == "DELETE" {
				path += "/unknown"
			}
			w = request(t, a, method, path, bytes.NewBufferString(`{"file":"a.txt"}`), map[string]string{"Authorization": "Bearer " + readerJWT, "Content-Type": "application/json"})
			expected := 403
			if role == "outsider" {
				expected = 404
			}
			if w.Code != expected {
				t.Fatalf("%s %s: %d %s", role, method, w.Code, w.Body.String())
			}
		}
	}
	for _, auth := range []string{"", "Bearer " + token} {
		if w = request(t, a, "POST", endpoint, bytes.NewBufferString(`{"file":"a.txt"}`), map[string]string{"Authorization": auth}); w.Code != 401 {
			t.Fatalf("share creation without JWT: %d", w.Code)
		}
	}
	// Even the same owner must address a share through its own project.
	w = request(t, a, "POST", "/api/projects", bytes.NewBufferString(`{"name":"other","type":"artifact"}`), headers)
	var other Project
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &other) != nil {
		t.Fatal(w.Body.String())
	}
	share := ArtifactShare{ID: "scope-test", ProjectID: pid, File: "a.txt"}
	if err := a.db.Create(&share).Error; err != nil {
		t.Fatal(err)
	}
	if w = request(t, a, "DELETE", fmt.Sprintf("/api/projects/%d/shares/%s", other.ID, share.ID), nil, headers); w.Code != 404 {
		t.Fatalf("deleted another project's share: %d", w.Code)
	}
	w = request(t, a, "GET", fmt.Sprintf("/api/projects/%d/shares", other.ID), nil, headers)
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatalf("listed another project's shares: %d %s", w.Code, w.Body.String())
	}
	w = request(t, a, "POST", "/api/projects", bytes.NewBufferString(`{"name":"timer","type":"scheduled"}`), headers)
	var project Project
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &project) != nil {
		t.Fatal(w.Body.String())
	}
	if w = request(t, a, "POST", fmt.Sprintf("/api/projects/%d/shares", project.ID), bytes.NewBufferString(`{"file":"a.txt"}`), headers); w.Code != 400 {
		t.Fatalf("scheduled project accepted share: %d", w.Code)
	}
}
