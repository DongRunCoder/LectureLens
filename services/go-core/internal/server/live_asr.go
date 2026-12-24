package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/asr"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"github.com/dongruncoder/lecture-lens/go-core/internal/secrets"
	"github.com/gorilla/websocket"
)

const liveASRProtocol = "lecture-lens-asr"
const livePCMBytesPerMS = 32 // 16 kHz mono, signed 16-bit little-endian.

var liveASRUpgrader = websocket.Upgrader{
	Subprotocols: []string{liveASRProtocol},
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		return origin == "file://" || allowedOrigin(origin)
	},
}

// Chromium's file renderer can send a literal file:// on a WS handshake, even
// though its fetches use null. Keep this exception scoped to the token-authenticated socket.
func isLiveASRFileSocket(r *http.Request) bool {
	return r.Header.Get("Origin") == "file://" && r.Method == http.MethodGet && websocket.IsWebSocketUpgrade(r) &&
		strings.HasPrefix(r.URL.Path, "/api/v1/lectures/") && strings.HasSuffix(r.URL.Path, "/live/asr")
}

type liveASRStart struct {
	CaptureID  string `json:"capture_id"`
	Provider   string `json:"provider"`
	Translate  *bool  `json:"translate"`
	StartMS    int64  `json:"start_ms"`
	Hotwords   bool   `json:"hotwords"`
	Correction *bool  `json:"correction"`
}

type liveASRDraft struct {
	LatencyMS  int64  `json:"latency_ms"`
	LectureID  string `json:"lecture_id"`
	SentenceID string `json:"sentence_id"`
	StartMS    int64  `json:"start_ms"`
	EndMS      int64  `json:"end_ms"`
	Text       string `json:"text"`
	Final      bool   `json:"final"`
	Cleared    bool   `json:"cleared,omitempty"`
}

func bailianClient(credentials secrets.BailianASRCredentials) (*asr.BailianClient, error) {
	wsURL, apiURL, err := asr.BailianWorkspaceURLs(credentials.Workspace, credentials.Region)
	if err != nil {
		return nil, err
	}
	// The local integration fixture is the only override. Credentials cannot be
	// redirected to an arbitrary endpoint through the renderer or environment.
	if ws, api := os.Getenv("BAILIAN_ASR_WS_URL"), os.Getenv("BAILIAN_ASR_API_BASE_URL"); ws != "" || api != "" {
		if !loopbackASRURL(ws, "ws") || !loopbackASRURL(api, "http") {
			return nil, errors.New("invalid loopback ASR fixture configuration")
		}
		wsURL, apiURL = ws, api
	}
	return asr.NewBailianClient(wsURL, apiURL), nil
}

func loopbackASRURL(rawURL, scheme string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && u.Scheme == scheme && u.User == nil && u.Port() != "" && u.Hostname() == "127.0.0.1"
}

func (s *Server) handleLiveASR(w http.ResponseWriter, r *http.Request) {
	protocols := websocket.Subprotocols(r)
	if len(protocols) != 2 || protocols[0] != liveASRProtocol || s.deps.Token == "" ||
		subtle.ConstantTimeCompare([]byte(protocols[1]), []byte(s.deps.Token)) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized", "实时字幕连接认证失败。")
		return
	}
	local, err := liveASRUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer local.Close()
	local.SetReadLimit(16000)
	_ = local.SetReadDeadline(time.Now().Add(5 * time.Second))
	kind, payload, err := local.ReadMessage()
	var start liveASRStart
	if err != nil || kind != websocket.TextMessage || json.Unmarshal(payload, &start) != nil || start.StartMS < 0 {
		writeLiveASRStatus(local, "error", "实时字幕开始位置无效。", false, false)
		return
	}
	lectureID := r.PathValue("id")
	s.audioSessionMu.Lock()
	state := s.deps.Hub.Session()
	if !state.Active || state.Paused || start.CaptureID != "" && state.CaptureID != start.CaptureID || state.LectureID != lectureID || start.StartMS < state.ElapsedMS-5 || start.StartMS > state.ElapsedMS+60_000 {
		s.audioSessionMu.Unlock()
		writeLiveASRStatus(local, "error", "实时字幕需要当前录音及有效的时间位置。", true, false)
		return
	}
	switch start.Provider {
	case "", "auto", "bailian", "deepgram", "local_vad":
	default:
		s.audioSessionMu.Unlock()
		writeLiveASRStatus(local, "error", "不支持的实时识别服务。", false, false)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if state.AudioLocalOnly {
		start.Provider = "local_vad"
	}
	take := &liveASRTake{captureID: state.CaptureID, cancel: cancel, id: rand.Text(), lectureID: lectureID, start: start.StartMS, stable: start.StartMS, translations: make(map[string]cachedTranslation),
		lastActive: time.Now(), active: true}
	if !s.liveASR.add(take) {
		s.audioSessionMu.Unlock()
		writeLiveASRStatus(local, "error", "这堂课已有一个实时字幕连接。", true, false)
		return
	}
	defer func() {
		// The recording queue owns all audio. A lost socket only releases its
		// reservation on unrecognized chunks, even on revocation or interruption.
		s.liveASR.end(take)
		notifyAudioWorker(s.audioAvailable)
	}()
	if err := s.deps.Repo.SetLocalASR(ctx, lectureID, start.StartMS, start.Provider == "local_vad"); err != nil {
		s.audioSessionMu.Unlock()
		writeLiveASRStatus(local, "error", "无法保存识别偏好，请重试。", true, false)
		return
	}
	if start.Provider == "local_vad" {
		s.deps.Hub.UpdateSession(func(st *LiveSessionState) { st.AudioLocalOnly = true })
	}
	s.audioSessionMu.Unlock()
	glossary, err := s.deps.Repo.ASRGlossary(ctx, state.CourseID)
	if err != nil {
		writeLiveASRStatus(local, "error", "暂时无法读取课程术语。", true, false)
		return
	}
	upstream, retryable := s.selectLive(ctx, start, state.CourseID, lectureID, glossary)
	if upstream == nil {
		if start.Provider == "local_vad" {
			writeLiveASRStatus(local, "error", "本地语音模型暂不可用。录音已保存在本地，安装模型后可离线补转写。", retryable, false)
		} else {
			writeLiveASRStatus(local, "error", "实时识别服务未配置或连接失败，录音仍在本地保存。", retryable, false)
		}
		return
	}
	defer upstream.cancel()
	defer upstream.Close()
	notice := upstream.notice
	s.liveASR.mu.Lock()
	take.provider = upstream.route.route.Provider
	take.route = upstream.route
	take.done = upstream.route.done
	take.guard = func(commit func() error) error { return s.deps.Vault.GuardLive(take.done, nil, commit) }
	s.liveASR.mu.Unlock()
	go func() {
		select {
		case <-take.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	local.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := local.WriteJSON(map[string]any{"type": "ready", "provider": take.provider, "model": take.route.route.Model, "message": notice, "retryable": false, "hotwords": upstream.hotwords}); err != nil {
		return
	}
	s.deps.Hub.UpdateSession(func(st *LiveSessionState) {
		if st.LectureID == lectureID && st.Active && !st.Paused && st.CaptureID == take.captureID && ctx.Err() == nil {
			st.ASRMode = take.provider + "_realtime"
			st.Notice = notice
		}
	})

	if start.Translate == nil || *start.Translate {
		wait := s.startRealtime(ctx, take, state, glossary)
		defer func() { cancel(); wait() }()
	}
	var correct func(string) string
	if start.Correction == nil || *start.Correction {
		correct = glossaryCorrection(glossary)
	}
	upstreamDone := make(chan error, 1)
	readerDone := make(chan struct{})
	defer func() {
		cancel()
		_ = upstream.Close()
		<-readerDone
	}()
	go func() {
		defer close(readerDone)
		upstreamDone <- s.readLiveASRSentences(ctx, take, upstream, correct)
	}()
	frames := make(chan liveASRFrame, 1)
	go readLiveASRFrames(ctx, local, frames)
	_ = s.forwardLiveASR(ctx, local, take, upstream, frames, upstreamDone)
}

func writeLiveASRStatus(socket *websocket.Conn, kind, message string, retryable, hotwords bool) error {
	_ = socket.SetWriteDeadline(time.Now().Add(2 * time.Second))
	return socket.WriteJSON(map[string]any{"type": kind, "message": message, "retryable": retryable, "hotwords": hotwords})
}

type liveASRFrame struct {
	kind int
	data []byte
}

func readLiveASRFrames(ctx context.Context, socket *websocket.Conn, frames chan<- liveASRFrame) {
	defer close(frames)
	for ctx.Err() == nil {
		_ = socket.SetReadDeadline(time.Now().Add(25 * time.Second))
		kind, data, err := socket.ReadMessage()
		if err != nil {
			return
		}
		select {
		case frames <- liveASRFrame{kind: kind, data: data}:
		case <-ctx.Done():
			return
		}
	}
}

func (s *Server) forwardLiveASR(ctx context.Context, local *websocket.Conn, take *liveASRTake, upstream asr.LiveSession,
	frames <-chan liveASRFrame, upstreamDone <-chan error) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-upstreamDone:
			retry := true
			var refused *asr.OpenError
			if errors.As(err, &refused) {
				retry = refused.Status >= 500 || refused.Status == 429 || refused.Status == 408
				if ctx.Err() == nil && !retry && take.route.key != "" {
					select {
					case <-take.route.done:
					default:
						if finish := s.liveBreaker.Begin(take.route.route, take.route.key); finish != nil {
							finish(refused.Status)
						}
					}
				}
			}
			_ = writeLiveASRStatus(local, "error", "流式识别中断，录音仍在本地保存。", retry, false)
			return err
		case frame, ok := <-frames:
			state := s.deps.Hub.Session()
			if !ok || frame.kind == websocket.TextMessage || !state.Active || state.Paused || state.CaptureID != take.captureID || state.LectureID != take.lectureID {
				return s.finishLiveASR(ctx, take, upstream, upstreamDone)
			}
			if frame.kind != websocket.BinaryMessage || len(frame.data) == 0 || len(frame.data)%2 != 0 || ctx.Err() != nil {
				return errors.New("invalid live ASR audio frame")
			}
			take.sendMu.Lock()
			if ctx.Err() != nil {
				take.sendMu.Unlock()
				return ctx.Err()
			}
			s.liveASR.sent(take, frame.data)
			err := upstream.SendPCM(frame.data)
			take.sendMu.Unlock()
			if err != nil {
				return err
			}
		}
	}
}

func (s *Server) finishLiveASR(ctx context.Context, take *liveASRTake, upstream asr.LiveSession, done <-chan error) error {
	if err := upstream.Finish(); err != nil {
		return err
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return context.DeadlineExceeded
	case err := <-done:
		if !errors.Is(err, io.EOF) {
			return err
		}
		s.liveASR.finished(take)
		return nil
	}
}

func (s *Server) readLiveASRSentences(ctx context.Context, take *liveASRTake, upstream asr.LiveSession, correct func(string) string) error {
	var draft liveASRDraft
	var history []string
	defer func() {
		if draft.SentenceID != "" && !draft.Final {
			draft.Cleared = true
			s.deps.Hub.Publish("asr_draft", draft)
		}
	}()
	for {
		sentence, err := upstream.Next()
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		received := time.Now()
		text := strings.TrimSpace(sentence.Text)
		if text == "" {
			continue
		}
		raw := []rune(text)
		if len(raw) > 4000 {
			return errors.New("live ASR sentence exceeds storage limit")
		}
		id := take.id + "-" + strconv.FormatInt(sentence.ID, 10)
		begin := take.start + sentence.BeginMS
		end := take.start + max(sentence.BeginMS, sentence.EndMS)
		if s.liveASR.isSilent(take, begin, end, sentence.Final) {
			if draft.SentenceID == id {
				draft.Cleared = true
				s.deps.Hub.Publish("asr_draft", draft)
				draft = liveASRDraft{}
			}
			continue
		}
		if end > begin {
			received = s.liveASR.audioTime(take, end, received)
		}
		suggestion := ""
		if sentence.Final && correct != nil {
			if fixed := correct(text); fixed != text && len([]rune(fixed)) <= 4000 {
				suggestion = fixed
			}
		}
		draft = liveASRDraft{LectureID: take.lectureID, SentenceID: id, Text: text, Final: sentence.Final,
			StartMS: begin, EndMS: end}
		if suggestion != "" {
			draft.Text = suggestion
		}
		item := asr.Sentence{ID: id, Text: draft.Text, StartMS: begin, EndMS: end, Revision: s.deps.Vault.ChatRevision(), Received: received}
		added := false
		if err := take.guard(func() error {
			if sentence.Final {
				var err error
				added, err = s.liveASR.addFinal(take, item.Revision, repo.TranscriptSegment{ID: id, StartMS: draft.StartMS, EndMS: draft.EndMS,
					RawText: text, RepairedText: suggestion})
				if err != nil || !added {
					return err
				}
			}
			draft.LatencyMS = time.Since(received).Milliseconds()
			s.deps.Hub.Publish("asr_draft", draft)
			if added {
				s.deps.Hub.Publish("asr_final_preview", draft)
			}
			return nil
		}); err != nil {
			return err
		}
		if added {
			item.Previous = append([]string{}, history...)
			history = append(history, item.Text)
			if len(history) > 3 {
				history = history[1:]
			}
			s.queueTranslation(take, item)
			notifyAudioWorker(s.audioAvailable)
		}
	}
}
