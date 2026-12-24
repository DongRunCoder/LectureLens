package asr

import (
	"context"
	"errors"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

const (
	bailianModel        = "fun-asr-realtime"
	bailianStartTimeout = 8 * time.Second
	bailianWriteTimeout = 4 * time.Second
	bailianDrainTimeout = 10 * time.Second
	bailianReadTimeout  = 65 * time.Second
	bailianMaxFrame     = 64 * 1024
)

var bailianWorkspaceID = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

type BailianConfig struct {
	APIKey            string
	VocabularyID      string
	LanguageHint      string
	Context           string
	SentenceSilenceMS int
}

type BailianWord struct {
	BeginMS     int64  `json:"begin_time"`
	EndMS       int64  `json:"end_time"`
	Text        string `json:"text"`
	Punctuation string `json:"punctuation"`
}

type BailianSentence struct {
	ID      int64         `json:"sentence_id"`
	BeginMS int64         `json:"begin_time"`
	EndMS   int64         `json:"end_time"`
	Text    string        `json:"text"`
	Final   bool          `json:"sentence_end"`
	Words   []BailianWord `json:"words"`
}

type bailianEvent struct {
	Header struct {
		Code   string `json:"error_code"`
		TaskID string `json:"task_id"`
		Event  string `json:"event"`
	} `json:"header"`
	Payload struct {
		Output struct {
			Sentence struct {
				BailianSentence
				Heartbeat bool `json:"heartbeat"`
			} `json:"sentence"`
		} `json:"output"`
	} `json:"payload"`
}

type BailianClient struct {
	Quota   *llm.Quota
	Meter   Meter
	wsURL   string
	apiBase string
	http    *http.Client
	// A task may reuse or update its course's cloud vocabulary after reconnecting.
	vocabularyMu sync.Mutex
}

func NewBailianClient(wsURL, apiBase string) *BailianClient {
	return &BailianClient{
		wsURL: wsURL, apiBase: strings.TrimRight(apiBase, "/"),
		http: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func BailianWorkspaceURLs(workspace, region string) (wsURL, apiBase string, err error) {
	workspace = strings.ToLower(strings.TrimSpace(workspace))
	if !bailianWorkspaceID.MatchString(workspace) {
		return "", "", errors.New("invalid Bailian workspace ID")
	}
	switch region = strings.TrimSpace(region); region {
	case "":
		region = "cn-beijing"
	case "cn-beijing", "ap-southeast-1":
	default:
		return "", "", errors.New("invalid Bailian ASR region")
	}
	host := workspace + "." + region + ".maas.aliyuncs.com"
	// The official public endpoint is available for API keys bound to a
	// default workspace. Named workspaces always use their dedicated endpoint.
	if workspace == "default" {
		host = "dashscope.aliyuncs.com"
		if region == "ap-southeast-1" {
			host = "dashscope-intl.aliyuncs.com"
		}
	}
	return "wss://" + host + "/api-ws/v1/inference", "https://" + host + "/api/v1", nil
}

// Only explicitly configured loopback fixtures may use unencrypted transport.
func validBailianEndpoint(raw, encrypted, local string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return false
	}
	if parsed.Scheme == encrypted {
		return true
	}
	ip := net.ParseIP(parsed.Hostname())
	return parsed.Scheme == local && ip != nil && ip.IsLoopback()
}

type BailianSession struct {
	conn     *websocket.Conn
	taskID   string
	ctx      context.Context
	close    func()
	writeMu  sync.Mutex
	finished bool
}

func (c *BailianClient) SetTransport(t *http.Transport) { c.http.Transport = t }

func (c *BailianClient) Open(ctx context.Context, cfg BailianConfig) (*BailianSession, error) {
	if !validBailianEndpoint(c.wsURL, "wss", "ws") || strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("Bailian ASR is missing its workspace or API key")
	}
	if cfg.SentenceSilenceMS != 0 && (cfg.SentenceSilenceMS < 200 || cfg.SentenceSilenceMS > 6000) {
		return nil, errors.New("invalid Bailian ASR sentence silence interval")
	}
	startup, stopStartup := context.WithTimeout(ctx, bailianStartTimeout)
	defer stopStartup()
	dialer := liveDialer(nil)
	if tr, ok := c.http.Transport.(*http.Transport); ok {
		dialer = liveDialer(tr.Proxy)
	}
	conn, response, err := dialer.DialContext(startup, c.wsURL, http.Header{
		"Authorization": {"Bearer " + strings.TrimSpace(cfg.APIKey)},
		"User-Agent":    {"LectureLens"},
	})
	if err != nil {
		if response != nil {
			if response.Body != nil {
				_ = response.Body.Close()
			}
			return nil, &OpenError{Status: response.StatusCode, RetryAfter: response.Header.Get("Retry-After")}
		}
		return nil, errors.New("Bailian ASR connection unavailable")
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	closeConn := sync.OnceFunc(func() { _ = conn.Close() })
	context.AfterFunc(sessionCtx, closeConn)
	session := &BailianSession{
		conn: conn, taskID: uuid.NewString(), ctx: sessionCtx,
		close: func() { cancel(); closeConn() },
	}
	conn.SetReadLimit(1024 * 1024)
	deadline, _ := startup.Deadline()
	if err := conn.SetReadDeadline(deadline); err != nil {
		session.close()
		return nil, errors.New("Bailian ASR connection unavailable")
	}
	if err := session.sendControl("run-task", bailianStartPayload(cfg)); err != nil {
		session.close()
		return nil, err
	}
	event, err := session.readEvent()
	if err != nil || event.Header.Event != "task-started" {
		session.close()
		if err == nil && event.Header.Event == "task-failed" {
			return nil, event.failure()
		}
		return nil, errors.New("Bailian ASR did not start the recognition task")
	}
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(bailianReadTimeout))
	})
	go session.keepAlive()
	return session, nil
}

func bailianStartPayload(cfg BailianConfig) map[string]any {
	params := map[string]any{"format": "pcm", "sample_rate": 16000, "heartbeat": true}
	if cfg.VocabularyID != "" {
		params["vocabulary_id"] = cfg.VocabularyID
	}
	if cfg.LanguageHint != "" {
		params["language_hints"] = []string{cfg.LanguageHint}
	}
	if cfg.SentenceSilenceMS != 0 {
		params["max_sentence_silence"] = cfg.SentenceSilenceMS
	}
	input := map[string]any{}
	contextText := []rune(strings.TrimSpace(cfg.Context))
	if len(contextText) > 0 {
		input["context"] = []any{map[string]any{
			"role": "user",
			"content": []any{map[string]string{
				"type": "input_text", "text": string(contextText[:min(400, len(contextText))]),
			}},
		}}
	}
	return map[string]any{
		"task_group": "audio", "task": "asr", "function": "recognition", "model": bailianModel,
		"parameters": params, "input": input,
	}
}

func (s *BailianSession) sendControl(action string, payload map[string]any) error {
	if err := s.conn.SetWriteDeadline(time.Now().Add(bailianWriteTimeout)); err != nil {
		return errors.New("Bailian ASR connection unavailable")
	}
	if err := s.conn.WriteJSON(map[string]any{
		"header":  map[string]string{"action": action, "task_id": s.taskID, "streaming": "duplex"},
		"payload": payload,
	}); err != nil {
		return errors.New("Bailian ASR control message failed")
	}
	return nil
}

func (s *BailianSession) SendPCM(pcm []byte) error {
	if len(pcm) == 0 || len(pcm) > bailianMaxFrame || len(pcm)%2 != 0 {
		return errors.New("invalid Bailian PCM16 frame")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.finished || s.ctx.Err() != nil {
		return io.ErrClosedPipe
	}
	if err := s.conn.SetWriteDeadline(time.Now().Add(bailianWriteTimeout)); err != nil {
		return errors.New("Bailian ASR connection unavailable")
	}
	if err := s.conn.WriteMessage(websocket.BinaryMessage, pcm); err != nil {
		s.close()
		return errors.New("Bailian ASR audio send failed")
	}
	return nil
}

// Finish sends the input terminator. Continue calling Next until io.EOF so a
// sentence spoken immediately before recording stopped can still be finalized.
func (s *BailianSession) Finish() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.finished {
		return nil
	}
	s.finished = true
	if err := s.sendControl("finish-task", map[string]any{"input": map[string]any{}}); err != nil {
		s.close()
		return err
	}
	drain, cancel := context.WithTimeout(s.ctx, bailianDrainTimeout)
	context.AfterFunc(drain, func() { cancel(); s.close() })
	return nil
}

// Next has one reader, which may run concurrently with SendPCM and Finish.
func (s *BailianSession) Next() (BailianSentence, error) {
	for {
		if err := s.conn.SetReadDeadline(time.Now().Add(bailianReadTimeout)); err != nil {
			return BailianSentence{}, errors.New("Bailian ASR connection unavailable")
		}
		event, err := s.readEvent()
		if err != nil {
			return BailianSentence{}, err
		}
		switch event.Header.Event {
		case "task-finished":
			return BailianSentence{}, io.EOF
		case "task-failed":
			return BailianSentence{}, event.failure()
		case "result-generated":
			sentence := event.Payload.Output.Sentence
			if !sentence.Heartbeat && sentence.ID > 0 {
				// Preserve empty final events: they still mark a completed audio range.
				if sentence.Final || strings.TrimSpace(sentence.Text) != "" {
					return sentence.BailianSentence, nil
				}
			}
		}
	}
}

func (event bailianEvent) failure() error {
	status := 502
	switch strings.ToLower(event.Header.Code) {
	case "invalidapikey", "invalid_api_key", "unauthorized", "authenticationfailed", "authfailed", "invalidkey":
		status = 401
	case "accessdenied", "forbidden", "permissiondenied":
		status = 403
	case "invalidparameter", "invalidparam", "invalidrequest":
		status = 400
	case "throttling", "throttling.ratequota":
		status = 429
	}
	return &OpenError{Status: status}
}

func (s *BailianSession) readEvent() (bailianEvent, error) {
	var event bailianEvent
	if err := s.conn.ReadJSON(&event); err != nil {
		if canceled := s.ctx.Err(); canceled != nil {
			return event, canceled
		}
		return event, errors.New("Bailian ASR result connection interrupted")
	}
	if event.Header.TaskID != s.taskID || event.Header.Event == "" {
		return event, errors.New("invalid Bailian ASR result event")
	}
	return event, nil
}

func (s *BailianSession) keepAlive() {
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ping.C:
			if err := s.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(bailianWriteTimeout)); err != nil {
				s.close()
				return
			}
		}
	}
}

func (s *BailianSession) Close() error {
	s.close()
	return nil
}

type OpenError struct {
	Status     int
	RetryAfter string
}

func (e *OpenError) Error() string {
	return fmt.Sprintf("ASR connection refused (HTTP %d)", e.Status)
}
