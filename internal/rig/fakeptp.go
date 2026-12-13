package rig

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

const currentScriptVersion = "0.10.0"

type Answer struct {
	status     int
	body       []byte
	assignment *assignment
	before     func()
}

func (a Answer) After(do func()) Answer {
	a.before = do
	return a
}

type assignment struct {
	torrentID      string
	scriptVersion  string
	downloadStatus int
	downloadBody   []byte
}

func Assign(torrentID string, torrent Torrent) Answer {
	return AssignWithScriptVersion(torrentID, torrent, currentScriptVersion)
}

func AssignWithScriptVersion(torrentID string, torrent Torrent, scriptVersion string) Answer {
	return Answer{assignment: &assignment{
		torrentID:      torrentID,
		scriptVersion:  scriptVersion,
		downloadStatus: http.StatusOK,
		downloadBody:   torrent.Data,
	}}
}

func AssignWithDownload(torrentID string, downloadStatus int, downloadBody []byte) Answer {
	return Answer{assignment: &assignment{
		torrentID:      torrentID,
		scriptVersion:  currentScriptVersion,
		downloadStatus: downloadStatus,
		downloadBody:   downloadBody,
	}}
}

func PTPError(text string) Answer {
	return jsonAnswer(map[string]any{"Status": "Error", "Error": text})
}

func PTPMessage(text string) Answer {
	return jsonAnswer(map[string]any{"Status": "Error", "Message": text})
}

func HTTPStatus(status int, body string) Answer {
	return Answer{status: status, body: []byte(body)}
}

func jsonAnswer(value map[string]any) Answer {
	body, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return Answer{status: http.StatusOK, body: body}
}

type Request struct {
	Time    time.Time
	Path    string
	Query   url.Values
	APIUser string
	APIKey  string
}

type FakePTP struct {
	t      testing.TB
	server *httptest.Server

	mu        sync.Mutex
	scripts   map[string][]Answer
	downloads map[string]*assignment
	requests  []Request
}

func NewFakePTP(t testing.TB) *FakePTP {
	t.Helper()
	p := &FakePTP{
		t:         t,
		scripts:   make(map[string][]Answer),
		downloads: make(map[string]*assignment),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /archive.php", p.serveArchive)
	mux.HandleFunc("GET /torrents.php", p.serveDownload)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p.record(r)
		p.unscripted(w, r)
	})
	p.server = httptest.NewServer(mux)
	t.Cleanup(p.server.Close)
	return p
}

func (p *FakePTP) URL() string {
	return p.server.URL
}

func (p *FakePTP) Script(container string, answers ...Answer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scripts[container] = append(p.scripts[container], answers...)
}

func (p *FakePTP) Requests() []Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Request, len(p.requests))
	for i, request := range p.requests {
		request.Query = request.Query.Clone()
		out[i] = request
	}
	return out
}

func (p *FakePTP) RequestsTo(path string) []Request {
	var out []Request
	for _, request := range p.Requests() {
		if request.Path == path {
			out = append(out, request)
		}
	}
	return out
}

func (p *FakePTP) record(r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, Request{
		Time:    time.Now(),
		Path:    r.URL.Path,
		Query:   r.URL.Query(),
		APIUser: r.Header.Get("ApiUser"),
		APIKey:  r.Header.Get("ApiKey"),
	})
}

func (p *FakePTP) serveArchive(w http.ResponseWriter, r *http.Request) {
	p.record(r)
	container := r.URL.Query().Get("ContainerName")

	p.mu.Lock()
	queue := p.scripts[container]
	if r.URL.Query().Get("action") != "fetch" || len(queue) == 0 {
		p.mu.Unlock()
		p.unscripted(w, r)
		return
	}
	answer := queue[0]
	p.scripts[container] = queue[1:]
	if answer.assignment != nil && answer.assignment.torrentID != "" {
		p.downloads[answer.assignment.torrentID] = answer.assignment
	}
	p.mu.Unlock()

	if answer.before != nil {
		answer.before()
	}
	if answer.assignment == nil {
		w.WriteHeader(answer.status)
		w.Write(answer.body)
		return
	}
	body, err := json.Marshal(map[string]any{
		"Status":        "Ok",
		"TorrentID":     answer.assignment.torrentID,
		"ContainerID":   1,
		"ScriptVersion": answer.assignment.scriptVersion,
	})
	if err != nil {
		panic(err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(body)
}

func (p *FakePTP) serveDownload(w http.ResponseWriter, r *http.Request) {
	p.record(r)

	p.mu.Lock()
	download, ok := p.downloads[r.URL.Query().Get("id")]
	p.mu.Unlock()
	if r.URL.Query().Get("action") != "download" || !ok {
		p.unscripted(w, r)
		return
	}

	w.WriteHeader(download.downloadStatus)
	w.Write(download.downloadBody)
}

func (p *FakePTP) unscripted(w http.ResponseWriter, r *http.Request) {
	p.t.Errorf("fake PTP got a request with no scripted answer: %s %s", r.Method, r.URL.RequestURI())
	http.Error(w, "fake PTP has no scripted answer for this request", http.StatusInternalServerError)
}
