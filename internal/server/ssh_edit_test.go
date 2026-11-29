package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func sshTestKey(t *testing.T, passphrase string) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(private, "test")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(private, "test", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}

func TestEditSSHCredential(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.SecretEncryptionKey = "12345678901234567890123456789012"
	headers := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + loginToken(t, a)}
	key := sshTestKey(t, "original-pass")
	call := func(method, path string, body any, status int) SSHCredential {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := request(t, a, method, path, bytes.NewReader(data), headers)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		for _, secret := range []string{`"private_key":`, `"passphrase":`, "original-pass", "replacement-pass", "PRIVATE KEY"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatalf("response exposes secret %q", secret)
			}
		}
		var result SSHCredential
		if status < 300 && json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Body.String())
		}
		return result
	}
	created := call("POST", "/api/ssh-credentials", map[string]any{"name": "deploy", "private_key": key, "passphrase": "original-pass"}, 201)
	endpoint := fmt.Sprintf("/api/ssh-credentials/%d", created.ID)
	var before SSHCredential
	a.db.First(&before, created.ID)
	renamed := call("PUT", endpoint, map[string]any{"name": "renamed", "private_key": "", "passphrase": ""}, 200)
	var after SSHCredential
	a.db.First(&after, created.ID)
	if renamed.ID != created.ID || renamed.Name != "renamed" || before.PrivateKeyEncrypted != after.PrivateKeyEncrypted || before.PassphraseEncrypted != after.PassphraseEncrypted || before.Fingerprint != after.Fingerprint {
		t.Fatal("rename did not preserve credential identity and secrets")
	}
	// Invalid updates must preserve every stored field, including the name.
	call("PUT", endpoint, map[string]any{"name": "bad", "private_key": "invalid"}, 400)
	a.db.First(&after, created.ID)
	if after.Name != "renamed" || after.PrivateKeyEncrypted != before.PrivateKeyEncrypted {
		t.Fatal("invalid update changed credential")
	}
	newKey := sshTestKey(t, "original-pass")
	replaced := call("PUT", endpoint, map[string]any{"name": "replaced", "private_key": newKey}, 200)
	if replaced.Fingerprint == before.Fingerprint || replaced.PublicKey == before.PublicKey {
		t.Fatal("replacement did not refresh public key and fingerprint")
	}
	a.db.First(&after, created.ID)
	plain, err := decryptSecret(a.cfg.SecretEncryptionKey, after.PrivateKeyEncrypted)
	if err != nil || plain != strings.TrimSpace(newKey) || after.PassphraseEncrypted != before.PassphraseEncrypted {
		t.Fatal("replacement did not preserve original passphrase")
	}
	newKey = sshTestKey(t, "replacement-pass")
	call("PUT", endpoint, map[string]any{"name": "new-pass", "private_key": newKey, "passphrase": "replacement-pass"}, 200)
	a.db.First(&after, created.ID)
	plain, err = decryptSecret(a.cfg.SecretEncryptionKey, after.PassphraseEncrypted)
	if err != nil || plain != "replacement-pass" {
		t.Fatal("replacement passphrase not encrypted correctly")
	}
	call("PUT", endpoint, map[string]any{"name": "bad", "clear_passphrase": true}, 400)
	newKey = sshTestKey(t, "")
	call("PUT", endpoint, map[string]any{"name": "no-pass", "private_key": newKey, "clear_passphrase": true}, 200)
	a.db.First(&after, created.ID)
	if after.PassphraseEncrypted != "" {
		t.Fatal("passphrase was not cleared")
	}
	call("PUT", endpoint, map[string]any{"name": "conflict", "passphrase": "value", "clear_passphrase": true}, 400)
}

func TestEditSSHConnectionAuthentication(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.SecretEncryptionKey = "12345678901234567890123456789012"
	headers := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + loginToken(t, a)}
	call := func(method, path string, body any, status int) SSHConnection {
		t.Helper()
		data, _ := json.Marshal(body)
		w := request(t, a, method, path, bytes.NewReader(data), headers)
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "secret-password") || strings.Contains(w.Body.String(), "password_encrypted") {
			t.Fatal("password exposed")
		}
		var result SSHConnection
		if status < 300 && json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Body.String())
		}
		return result
	}
	body := connectionPayload{Name: "server", Host: "example.internal", Port: 22, Username: "deploy", AuthType: "password", Password: "secret-password", TimeoutSeconds: 10}
	created := call("POST", "/api/ssh-connections", body, 201)
	endpoint := fmt.Sprintf("/api/ssh-connections/%d", created.ID)
	var before, after SSHConnection
	a.db.First(&before, created.ID)
	body.Name, body.Host, body.Username, body.Port, body.TimeoutSeconds, body.Password = "edited", "new.internal", "runner", 2222, 30, ""
	edited := call("PUT", endpoint, body, 200)
	a.db.First(&after, created.ID)
	if edited.ID != created.ID || edited.Host != body.Host || edited.Port != 2222 || edited.TimeoutSeconds != 30 || edited.Username != "runner" || after.PasswordEncrypted != before.PasswordEncrypted {
		t.Fatal("connection edit did not preserve password or update fields")
	}
	body.Password = "new-secret-password"
	call("PUT", endpoint, body, 200)
	a.db.First(&after, created.ID)
	plain, err := decryptSecret(a.cfg.SecretEncryptionKey, after.PasswordEncrypted)
	if err != nil || plain != body.Password {
		t.Fatal("new password not stored correctly")
	}
	credential := SSHCredential{UserID: after.UserID, Name: "key"}
	if err := a.db.Create(&credential).Error; err != nil {
		t.Fatal(err)
	}
	body.AuthType, body.CredentialID, body.Password = "key", credential.ID, ""
	call("PUT", endpoint, body, 200)
	a.db.First(&after, created.ID)
	if after.PasswordEncrypted != "" || after.CredentialID != credential.ID {
		t.Fatal("switch to key left stale password")
	}
	body.AuthType, body.CredentialID = "password", 0
	call("PUT", endpoint, body, 400)
	a.db.First(&after, created.ID)
	if after.AuthType != "key" || after.CredentialID != credential.ID {
		t.Fatal("invalid auth switch changed stored connection")
	}
	body.Password = "secret-password"
	call("PUT", endpoint, body, 200)
	a.db.First(&after, created.ID)
	if after.AuthType != "password" || after.CredentialID != 0 {
		t.Fatal("switch to password left stale credential")
	}
}

func TestSSHResourceEditOwnership(t *testing.T) {
	a, _ := testApp(t)
	jwt := loginToken(t, a)
	owner := User{Username: "other-owner", PasswordHash: "unused"}
	if err := a.db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	credential := SSHCredential{UserID: owner.ID, Name: "private-key"}
	connection := SSHConnection{UserID: owner.ID, Name: "private-server", AuthType: "password"}
	a.db.Create(&credential)
	a.db.Create(&connection)
	headers := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + jwt}
	for _, path := range []string{fmt.Sprintf("/api/ssh-credentials/%d", credential.ID), fmt.Sprintf("/api/ssh-connections/%d", connection.ID), "/api/ssh-credentials/9999", "/api/ssh-connections/9999"} {
		w := request(t, a, "PUT", path, bytes.NewBufferString(`{"name":"stolen"}`), headers)
		if w.Code != 404 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/api/ssh-credentials/bad", "/api/ssh-connections/bad"} {
		if w := request(t, a, "PUT", path, bytes.NewBufferString(`{}`), headers); w.Code != 400 {
			t.Fatalf("invalid id: %d", w.Code)
		}
	}
	a.db.First(&credential, credential.ID)
	a.db.First(&connection, connection.ID)
	if credential.Name != "private-key" || connection.Name != "private-server" {
		t.Fatal("modified another user's SSH resource")
	}
}
