package rig_test

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

type failureRecorder struct {
	testing.TB
	failures []string
}

func (r *failureRecorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, format)
}

func get(t *testing.T, rawURL string, header http.Header) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header = header
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", rawURL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

func archiveURL(ptp *rig.FakePTP, container string) string {
	return ptp.URL() + "/archive.php?" + url.Values{"action": {"fetch"}, "ContainerName": {container}}.Encode()
}

func downloadURL(ptp *rig.FakePTP, id string) string {
	return ptp.URL() + "/torrents.php?" + url.Values{"action": {"download"}, "id": {id}}.Encode()
}

func TestFakePTPListensOnLoopback(t *testing.T) {
	ptp := rig.NewFakePTP(t)
	parsed, err := url.Parse(ptp.URL())
	if err != nil {
		t.Fatalf("parse %q: %v", ptp.URL(), err)
	}
	if host := parsed.Hostname(); host != "127.0.0.1" && host != "::1" {
		t.Errorf("fake PTP listens on %q, want a loopback IP literal", host)
	}
}

func TestFakePTPServesScriptedAnswersInOrder(t *testing.T) {
	ptp := rig.NewFakePTP(t)
	torrent, err := rig.DeclaredTorrent("Some.Film", 1<<20)
	if err != nil {
		t.Fatalf("DeclaredTorrent: %v", err)
	}
	ptp.Script("films",
		rig.Assign("101", torrent),
		rig.PTPError("no torrents left"),
		rig.PTPMessage("try later"),
		rig.HTTPStatus(http.StatusServiceUnavailable, "down"),
		rig.AssignWithDownload("102", http.StatusNotFound, []byte("gone")),
		rig.AssignWithScriptVersion("", torrent, "9.9"),
	)

	var answers []map[string]any
	var statuses []int
	for range 6 {
		status, body := get(t, archiveURL(ptp, "films"), nil)
		statuses = append(statuses, status)
		var answer map[string]any
		if status == http.StatusOK {
			if err := json.Unmarshal(body, &answer); err != nil {
				t.Fatalf("decode %q: %v", body, err)
			}
		}
		answers = append(answers, answer)
	}

	if answers[0]["Status"] != "Ok" || answers[0]["TorrentID"] != "101" || answers[0]["ScriptVersion"] == "" || answers[0]["ContainerID"] == nil {
		t.Errorf("assignment = %v", answers[0])
	}
	if answers[1]["Status"] == "Ok" || answers[1]["Error"] != "no torrents left" {
		t.Errorf("PTP error = %v", answers[1])
	}
	if answers[2]["Status"] == "Ok" || answers[2]["Message"] != "try later" {
		t.Errorf("PTP message = %v", answers[2])
	}
	if statuses[3] != http.StatusServiceUnavailable {
		t.Errorf("HTTP status answer = %d", statuses[3])
	}
	if answers[5]["Status"] != "Ok" || answers[5]["TorrentID"] != "" || answers[5]["ScriptVersion"] != "9.9" {
		t.Errorf("assignment without ID = %v", answers[5])
	}

	if status, body := get(t, downloadURL(ptp, "101"), nil); status != http.StatusOK || !bytes.Equal(body, torrent.Data) {
		t.Errorf("download of 101 = %d with %d bytes, want the torrent", status, len(body))
	}
	if status, body := get(t, downloadURL(ptp, "102"), nil); status != http.StatusNotFound || string(body) != "gone" {
		t.Errorf("download of 102 = %d %q, want the scripted failure", status, body)
	}
}

func TestFakePTPLogsRequests(t *testing.T) {
	ptp := rig.NewFakePTP(t)
	ptp.Script("films", rig.PTPError("nothing"))

	get(t, archiveURL(ptp, "films")+"&ContainerSize=5T", http.Header{"Apiuser": {"user"}, "Apikey": {"key"}})

	requests := ptp.RequestsTo("/archive.php")
	if len(requests) != 1 {
		t.Fatalf("logged %d requests, want 1", len(requests))
	}
	got := requests[0]
	if got.Query.Get("ContainerName") != "films" || got.Query.Get("ContainerSize") != "5T" {
		t.Errorf("query = %v", got.Query)
	}
	if got.APIUser != "user" || got.APIKey != "key" {
		t.Errorf("headers = %q, %q", got.APIUser, got.APIKey)
	}
	if got.Time.IsZero() {
		t.Error("request has no time")
	}
}

func TestFakePTPFailsTheScenarioOnAnUnscriptedRequest(t *testing.T) {
	requests := map[string]func(*rig.FakePTP) string{
		"container without script": func(ptp *rig.FakePTP) string { return archiveURL(ptp, "other") },
		"script used up":           func(ptp *rig.FakePTP) string { return archiveURL(ptp, "films") },
		"torrent never assigned":   func(ptp *rig.FakePTP) string { return downloadURL(ptp, "999") },
		"unknown path":             func(ptp *rig.FakePTP) string { return ptp.URL() + "/user.php" },
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			recorder := &failureRecorder{TB: t}
			ptp := rig.NewFakePTP(recorder)
			ptp.Script("films", rig.PTPError("nothing"))
			get(t, archiveURL(ptp, "films"), nil)
			if len(recorder.failures) != 0 {
				t.Fatalf("scripted request failed the scenario: %v", recorder.failures)
			}

			status, _ := get(t, request(ptp), nil)
			if status < 400 {
				t.Errorf("status = %d, want an HTTP error", status)
			}
			if len(recorder.failures) != 1 || !strings.Contains(recorder.failures[0], "no scripted answer") {
				t.Errorf("failures = %v, want one for the unscripted request", recorder.failures)
			}
		})
	}
}
