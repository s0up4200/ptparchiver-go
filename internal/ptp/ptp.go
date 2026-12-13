package ptp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/docker/go-units"
	"github.com/rs/zerolog"
	"github.com/zeebo/bencode"
)

const (
	ServerVersion           = "0.10.0"
	DefaultHTTPTimeout      = 60 * time.Second
	maxHTTPRedirects        = 10
	maxArchiveResponseBytes = 1 << 20
	maxTorrentBytes         = 32 << 20
)

type FetchRequest struct {
	ContainerName string
	ContainerSize string
	MaxStalled    int
}

type FetchedTorrent struct {
	ID        string
	Name      string
	TotalSize int64
	Data      []byte
}

type archiveResponse struct {
	Status        string `json:"Status"`
	Error         string `json:"Error"`
	Message       string `json:"Message"`
	ContainerID   any    `json:"ContainerID"`
	ScriptVersion string `json:"ScriptVersion"`
	TorrentID     string `json:"TorrentID"`
}

type torrentMetadata struct {
	Info *torrentInfo `bencode:"info"`
}

type torrentInfo struct {
	Name   string         `bencode:"name"`
	Length *int64         `bencode:"length"`
	Files  *[]torrentFile `bencode:"files"`
}

type torrentFile struct {
	Length *int64   `bencode:"length"`
	Path   []string `bencode:"path"`
}

type Source struct {
	baseURL    *url.URL
	apiUser    string
	apiKey     string
	httpClient *http.Client
	log        zerolog.Logger
}

type Option func(*sourceOptions)

type sourceOptions struct {
	httpClient *http.Client
	logger     zerolog.Logger
}

func WithLogger(logger zerolog.Logger) Option {
	return func(o *sourceOptions) {
		o.logger = logger
	}
}

func WithHTTPClient(hc *http.Client) Option {
	return func(o *sourceOptions) {
		o.httpClient = hc
	}
}

func New(baseURL, apiUser, apiKey string, opts ...Option) (*Source, error) {
	var options sourceOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	parsed, err := parseBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	return &Source{
		baseURL:    parsed,
		apiUser:    apiUser,
		apiKey:     apiKey,
		httpClient: newHTTPClient(options.httpClient),
		log:        options.logger,
	}, nil
}

func newHTTPClient(base *http.Client) *http.Client {
	var hc http.Client
	var baseCheckRedirect func(*http.Request, []*http.Request) error
	if base != nil {
		hc = *base
		baseCheckRedirect = base.CheckRedirect
	}
	if hc.Timeout <= 0 {
		hc.Timeout = DefaultHTTPTimeout
	}
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := validateRedirect(req, via); err != nil {
			return err
		}
		if len(via) >= maxHTTPRedirects {
			return fmt.Errorf("stopped after %d redirects", maxHTTPRedirects)
		}
		if baseCheckRedirect != nil {
			return baseCheckRedirect(req, via)
		}
		return nil
	}
	return &hc
}

func validateRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return errors.New("refusing redirect without origin request")
	}

	origin := via[0].URL
	prev := via[len(via)-1].URL
	target := req.URL

	targetScheme := strings.ToLower(target.Scheme)
	originScheme := strings.ToLower(origin.Scheme)
	prevScheme := strings.ToLower(prev.Scheme)

	if targetScheme != "http" && targetScheme != "https" {
		return fmt.Errorf("refusing redirect to unsupported scheme %q", target.Scheme)
	}
	if (originScheme == "https" || prevScheme == "https") && targetScheme != "https" {
		return fmt.Errorf("refusing HTTPS downgrade redirect to %s", target.Scheme)
	}
	if !strings.EqualFold(origin.Hostname(), target.Hostname()) {
		return fmt.Errorf("refusing cross-host redirect from %q to %q", origin.Hostname(), target.Hostname())
	}

	prevPort := effectivePort(prev)
	targetPort := effectivePort(target)
	defaultHTTPUpgrade := prevScheme == "http" && targetScheme == "https" && prevPort == "80" && targetPort == "443"
	if prevPort != targetPort && !defaultHTTPUpgrade {
		return fmt.Errorf("refusing cross-port redirect from %q to %q", prev.Host, target.Host)
	}

	return nil
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func parseBaseURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("PTP base URL must not be empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid PTP base URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid PTP base URL %q", raw)
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed, nil
}

func readBoundedResponse(resp *http.Response, maxBytes int64) ([]byte, error) {
	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("response body of %d bytes exceeds maximum allowed size of %d bytes", resp.ContentLength, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response body exceeds maximum allowed size of %d bytes", maxBytes)
	}
	return data, nil
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	netErr, ok := errors.AsType[net.Error](err)
	return ok && netErr.Timeout()
}

func (s *Source) get(ctx context.Context, endpoint *url.URL, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("ApiUser", s.apiUser)
	req.Header.Set("ApiKey", s.apiKey)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected HTTP %s", resp.Status)
	}

	body, err := readBoundedResponse(resp, maxBytes)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	return body, nil
}

func (s *Source) Fetch(ctx context.Context, request FetchRequest) (FetchedTorrent, error) {
	fetchResp, err := s.fetchArchiveAssignment(ctx, request)
	if err != nil {
		return FetchedTorrent{}, err
	}

	torrentData, err := s.downloadTorrent(ctx, fetchResp.TorrentID)
	if err != nil {
		return FetchedTorrent{}, err
	}

	torrentName, totalSize, err := parseTorrentMetadata(torrentData)
	if err != nil {
		return FetchedTorrent{}, fmt.Errorf("invalid torrent payload for %s: %w", fetchResp.TorrentID, err)
	}

	s.log.Info().
		Str("status", fetchResp.Status).
		Interface("containerID", fetchResp.ContainerID).
		Str("torrentID", fetchResp.TorrentID).
		Str("torrent", torrentName).
		Str("size", units.HumanSize(float64(totalSize))).
		Msg("received fetch response from PTP")

	return FetchedTorrent{
		ID:        fetchResp.TorrentID,
		Name:      torrentName,
		TotalSize: totalSize,
		Data:      torrentData,
	}, nil
}

func parseTorrentMetadata(data []byte) (string, int64, error) {
	if len(data) == 0 {
		return "", 0, errors.New("empty torrent payload")
	}

	var meta torrentMetadata
	if err := bencode.DecodeBytes(data, &meta); err != nil {
		return "", 0, fmt.Errorf("decode bencode: %w", err)
	}
	if meta.Info == nil {
		return "", 0, errors.New("torrent missing info dictionary")
	}
	if strings.TrimSpace(meta.Info.Name) == "" {
		return "", 0, errors.New("torrent info missing name")
	}

	hasLength := meta.Info.Length != nil
	hasFiles := meta.Info.Files != nil
	if hasLength && hasFiles {
		return "", 0, errors.New("torrent info must not define both length and files")
	}
	if !hasLength && (!hasFiles || len(*meta.Info.Files) == 0) {
		return "", 0, errors.New("torrent info must define either length or files")
	}

	if hasLength {
		if *meta.Info.Length < 0 {
			return "", 0, fmt.Errorf("torrent has negative length %d", *meta.Info.Length)
		}
		return meta.Info.Name, *meta.Info.Length, nil
	}

	var totalSize int64
	for i, file := range *meta.Info.Files {
		if file.Length == nil {
			return "", 0, fmt.Errorf("torrent file %d missing length", i)
		}
		if *file.Length < 0 {
			return "", 0, fmt.Errorf("torrent file %d has negative length %d", i, *file.Length)
		}
		if *file.Length > math.MaxInt64-totalSize {
			return "", 0, errors.New("torrent total size overflows int64")
		}
		totalSize += *file.Length
	}

	return meta.Info.Name, totalSize, nil
}

func (s *Source) fetchArchiveAssignment(ctx context.Context, request FetchRequest) (archiveResponse, error) {
	archiveURL := s.baseURL.JoinPath("archive.php")
	q := archiveURL.Query()
	q.Set("action", "fetch")
	q.Set("ContainerName", request.ContainerName)
	q.Set("ContainerSize", request.ContainerSize)
	q.Set("MaxStalled", strconv.Itoa(request.MaxStalled))
	archiveURL.RawQuery = q.Encode()

	body, err := s.get(ctx, archiveURL, maxArchiveResponseBytes)
	if err != nil {
		if isTimeoutError(err) {
			s.log.Warn().
				Err(err).
				Str("container", request.ContainerName).
				Msg("PTP archive request timed out; outcome unknown and a torrent may have been assigned on PTP")
		}
		return archiveResponse{}, fmt.Errorf("fetch archive assignment from PTP: %w", err)
	}

	var fetchResp archiveResponse
	if err := json.Unmarshal(body, &fetchResp); err != nil {
		return archiveResponse{}, fmt.Errorf("decode fetch response: %w", err)
	}

	s.checkScriptVersion(fetchResp.ScriptVersion)

	if fetchResp.Status != "Ok" {
		errorMsg := cmp.Or(fetchResp.Error, fetchResp.Message, "unknown error")
		return archiveResponse{}, fmt.Errorf("PTP API returned error: %s", errorMsg)
	}

	fetchResp.TorrentID = strings.TrimSpace(fetchResp.TorrentID)
	if fetchResp.TorrentID == "" {
		return archiveResponse{}, errors.New("PTP archive response missing TorrentID")
	}

	return fetchResp, nil
}

func (s *Source) downloadTorrent(ctx context.Context, torrentID string) ([]byte, error) {
	downloadURL := s.baseURL.JoinPath("torrents.php")
	dq := downloadURL.Query()
	dq.Set("action", "download")
	dq.Set("id", torrentID)
	downloadURL.RawQuery = dq.Encode()

	torrentData, err := s.get(ctx, downloadURL, maxTorrentBytes)
	if err != nil {
		return nil, fmt.Errorf("download torrent %s from PTP: %w", torrentID, err)
	}

	return torrentData, nil
}

func (s *Source) checkScriptVersion(scriptVersion string) {
	if scriptVersion == "" {
		return
	}

	serverVerStr := scriptVersion
	if !strings.Contains(serverVerStr, ".") {
		serverVerStr += ".0"
	}

	serverVer, err := semver.NewVersion(serverVerStr)
	if err != nil {
		s.log.Warn().Err(err).Str("version", serverVerStr).Msg("invalid server version format")
		return
	}

	currentVer, err := semver.NewVersion(ServerVersion)
	if err != nil {
		s.log.Warn().Err(err).Str("version", ServerVersion).Msg("invalid current version format")
		return
	}

	if serverVer.GreaterThan(currentVer) {
		s.log.Warn().
			Str("currentVersion", currentVer.String()).
			Str("pythonVersion", serverVer.String()).
			Msg("newer version of the official Python script is available - check for important changes")
	}
}
