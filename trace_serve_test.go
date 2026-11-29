package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/madebywelch/recap/engine"
)

func TestNotesBuiltBinary(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "recap")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build recap: %v\n%s", err, out)
	}
	const fixture = "testdata/trace-codex.jsonl"
	t.Run("cli", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "notes.json")
		run := func(args ...string) string {
			t.Helper()
			out, err := exec.Command(binary, append(args, "--notes", path)...).CombinedOutput()
			if err != nil {
				t.Fatalf("recap %s: %v\n%s", args[0], err, out)
			}
			return string(out)
		}
		id := strings.TrimSpace(run("note", "add", fixture, "--event", "e5", "Follow the user request"))
		output := run("trace", fixture, "--format", "json")
		var trace engine.Trace
		if err := json.Unmarshal([]byte(output), &trace); err != nil {
			t.Fatal(err)
		}
		if len(trace.Notes) != 1 {
			t.Fatalf("expected one note, got %d", len(trace.Notes))
		}
		n := trace.Notes[0]
		if id == "" || n.ID != id || n.EventID != "e5" || n.Orphaned || n.Anchor.Source == nil ||
			*n.Anchor.Source != trace.Events[4].Source || n.Text != "Follow the user request" || n.Author == "" {
			t.Fatalf("note did not resolve to the right event: %+v", n)
		}
		for _, tc := range []struct {
			args []string
			code int
		}{
			{[]string{"add", fixture, "--event", "missing", "No event"}, 2},
			{[]string{"rm", fixture, "missing"}, 3},
			{[]string{"rm", fixture, id, "--revision", "0"}, 4},
			{[]string{"list", filepath.Join(t.TempDir(), "missing.jsonl")}, 1},
		} {
			out, err := exec.Command(binary, append(append([]string{"note"}, tc.args...), "--notes", path)...).CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.code || !bytes.HasPrefix(out, []byte("recap:")) {
				t.Fatalf("note %q: expected exit %d, got %v (%s)", tc.args[0], tc.code, err, out)
			}
		}
	})
	t.Run("serve", func(t *testing.T) {
		testTraceNotesHTTP(t, binary, fixture)
	})
}

func testTraceNotesHTTP(t *testing.T, binary, fixture string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notes.json")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "trace", fixture, "--serve", "--notes", path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	line := make(chan string, 1)
	go func() {
		address, _ := bufio.NewReader(stdout).ReadString('\n')
		line <- strings.TrimSpace(address)
	}()
	var address string
	select {
	case address = <-line:
	case <-ctx.Done():
		t.Fatal("server did not print an address")
	}
	if address == "" {
		_ = cmd.Wait()
		t.Fatalf("server exited without an address: %s", stderr.String())
	}
	page, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	token, err := hex.DecodeString(strings.Trim(page.Path, "/"))
	if page.Scheme != "http" || page.Hostname() != "127.0.0.1" || page.Port() == "" || page.Port() == "0" || len(token) != 32 || err != nil {
		t.Fatalf("bad server address: %s", address)
	}
	if conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.2", page.Port()), 250*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("server listens on an address other than 127.0.0.1")
	}
	conn, err := net.DialTimeout("tcp4", page.Host, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "OPTIONS * HTTP/1.1\r\nHost: "+page.Host+"\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	rawResponse, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	rawResponse.Body.Close()
	if rawResponse.StatusCode != http.StatusNotFound {
		t.Fatalf("server accepted an asterisk request without a token: %d", rawResponse.StatusCode)
	}

	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 4 * time.Second}
	origin := page.Scheme + "://" + page.Host
	api := address + "api/notes"
	apiPath := page.Path + "api/notes"
	request := func(method, endpoint, body, host, from string, status int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if host != "" {
			req.Host = host
		}
		if from != "" {
			req.Header.Set("Origin", from)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status {
			t.Fatalf("%s %s: expected %d, got %d (%s, %v)", method, req.URL.Path, status, res.StatusCode, data, err)
		}
		return data
	}
	list := func(data []byte) engine.ResolvedNotesDocument {
		t.Helper()
		var doc engine.ResolvedNotesDocument
		if err := json.Unmarshal(data, &doc); err != nil || doc.Schema != 1 || doc.Notes == nil || doc.SessionID != "codex-demo" {
			t.Fatalf("invalid API list: %s, %v", data, err)
		}
		return doc
	}
	checkDisk := func(revision uint64, count int, text string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc engine.NotesDocument
		if err := json.Unmarshal(data, &doc); err != nil || doc.Revision != revision || len(doc.Notes) != count {
			t.Fatalf("wrong notes on disk: %s, %v", data, err)
		}
		if count != 0 && (doc.Notes[0].Text != text || doc.Notes[0].Anchor.Source == nil ||
			doc.Notes[0].Anchor.Source.Line != 5 || bytes.Contains(data, []byte(`"event_id"`))) {
			t.Fatalf("wrong event anchor on disk: %s", data)
		}
	}

	pageData := request("GET", address, "", "", "", http.StatusOK)
	if !bytes.Contains(pageData, []byte(`"notes":[],"notes_api":{"url":"`+apiPath+`","revision":0}`)) {
		t.Fatal("page lacks the notes endpoint or revision")
	}
	if doc := list(request("GET", api, "", "", "", http.StatusOK)); doc.Revision != 0 || len(doc.Notes) != 0 {
		t.Fatal("new session has a revision or notes")
	}
	const add = `{"revision":0,"anchor":{"kind":"event","event_id":"e5"},"text":"First </script> note","author":"API"}`
	request("POST", origin+"/api/notes", add, "", "", http.StatusNotFound)
	request("POST", api, add, "foreign.example", "", http.StatusForbidden)
	request("POST", api, add, "", "https://foreign.example", http.StatusForbidden)
	request("POST", api, add, "", "null", http.StatusForbidden)
	request("GET", address+"anything-else", "", "", "", http.StatusNotFound)
	request("POST", api, "", "", origin, http.StatusUnsupportedMediaType)
	request("POST", api, `{"revision":0} {}`, "", origin, http.StatusBadRequest)
	request("POST", api, `{"text":"missing revision"}`, "", origin, http.StatusBadRequest)
	request("POST", api, `{"revision":0,"anchor":{"kind":"event","event_id":"missing"},"text":"Unknown"}`, "", origin, http.StatusBadRequest)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("refused requests created a notes file: %v", err)
	}

	added := list(request("POST", api, add, "", origin, http.StatusCreated))
	if added.Revision != 1 || len(added.Notes) != 1 || added.Notes[0].EventID != "e5" {
		t.Fatalf("wrong add response: %+v", added)
	}
	id := added.Notes[0].ID
	checkDisk(1, 1, "First </script> note")
	pageData = request("GET", address, "", "", "", http.StatusOK)
	if !bytes.Contains(pageData, []byte(`"revision":1`)) ||
		!bytes.Contains(pageData, []byte(`First \u003c/script\u003e note`)) {
		t.Fatal("served page did not reload and escape the notes")
	}
	stale := request("PATCH", api+"/"+id, `{"revision":0,"text":"Stale"}`, "", "", http.StatusConflict)
	var conflict traceAPIError
	if err := json.Unmarshal(stale, &conflict); err != nil || conflict.Code != "stale_revision" || conflict.Revision == nil || *conflict.Revision != 1 {
		t.Fatalf("wrong conflict response: %s, %v", stale, err)
	}
	checkDisk(1, 1, "First </script> note")
	edited := list(request("PATCH", api+"/"+id, `{"revision":1,"text":"Edited","tags":["checked"]}`, "", origin, http.StatusOK))
	if edited.Revision != 2 || len(edited.Notes) != 1 || edited.Notes[0].ID != id ||
		edited.Notes[0].Text != "Edited" || strings.Join(edited.Notes[0].Tags, ",") != "checked" {
		t.Fatalf("wrong edit response: %+v", edited)
	}
	checkDisk(2, 1, "Edited")

	removed := list(request("DELETE", api+"/"+id, `{"revision":2}`, "", origin, http.StatusOK))
	if removed.Revision != 3 || len(removed.Notes) != 0 {
		t.Fatalf("wrong delete response: %+v", removed)
	}
	checkDisk(3, 0, "")
	request("DELETE", api+"/"+id, `{"revision":3}`, "", origin, http.StatusNotFound)

	if runtime.GOOS != "windows" {
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("stop recap trace: %v (%s)", err, stderr.String())
		}
	}
}
