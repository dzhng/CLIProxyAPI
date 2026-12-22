package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

// Codex accepts audio input only on some ChatGPT plans. When every credential
// that could take the audio is unavailable, the 400 from the others would end
// the client's session, and resending the same history would hit it again.
const (
	audioUnsupportedMessage = "Audio input is not supported"

	// maxAudioTransientRetries bounds the extra rounds spent on the unmodified
	// request when a credential failed for a reason unrelated to audio.
	maxAudioTransientRetries = 2

	audioOmittedPlaceholder = `{"type":"input_text","text":"[Audio omitted: no account that accepts audio input is available right now, so you did not hear this clip. Do not describe its sound as if you had. Continue with other evidence, such as waveform, loudness or transcript tools.]"}`
)

var audioTransientRetryDelay = 500 * time.Millisecond

type audioRecoveryContextKey struct{}

// audioRecovery records, per request, how credentials failed in the current round.
type audioRecovery struct {
	mu        sync.Mutex
	rejected  bool
	transient bool
	retries   int
	stripped  bool
}

func withAudioRecovery(ctx context.Context) (context.Context, *audioRecovery) {
	if ctx == nil {
		ctx = context.Background()
	}
	recovery := &audioRecovery{}
	return context.WithValue(ctx, audioRecoveryContextKey{}, recovery), recovery
}

// observeAudioRecovery classifies one credential's failure.
func observeAudioRecovery(ctx context.Context, err error) {
	if ctx == nil || err == nil {
		return
	}
	recovery, _ := ctx.Value(audioRecoveryContextKey{}).(*audioRecovery)
	if recovery == nil {
		return
	}
	status := statusCodeFromError(err)
	recovery.mu.Lock()
	defer recovery.mu.Unlock()
	switch {
	case status == http.StatusBadRequest && strings.Contains(err.Error(), audioUnsupportedMessage):
		recovery.rejected = true
	case status == 0, status == http.StatusRequestTimeout, status >= http.StatusInternalServerError:
		recovery.transient = true
	}
}

// next decides whether a failed round should run again, and with which request.
func (r *audioRecovery) next(ctx context.Context, err error, req *cliproxyexecutor.Request, opts *cliproxyexecutor.Options) bool {
	r.mu.Lock()
	rejected, transient := r.rejected, r.transient
	r.rejected, r.transient = false, false
	r.mu.Unlock()
	if !rejected || r.stripped || ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return false
	}
	if transient && r.retries < maxAudioTransientRetries {
		r.retries++
		timer := time.NewTimer(audioTransientRetryDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
		logEntryWithRequestID(ctx).Warnf("audio recovery: retrying with audio after a transient failure | model=%s retry=%d", req.Model, r.retries)
		return true
	}
	if opts.SourceFormat != sdktranslator.FormatOpenAIResponse {
		return false
	}
	payload, count := omitResponsesInputAudio(req.Payload)
	if count == 0 {
		return false
	}
	if len(opts.OriginalRequest) > 0 {
		if bytes.Equal(opts.OriginalRequest, req.Payload) {
			opts.OriginalRequest = payload
		} else {
			opts.OriginalRequest, _ = omitResponsesInputAudio(opts.OriginalRequest)
		}
	}
	req.Payload = payload
	r.stripped = true
	logEntryWithRequestID(ctx).Warnf("audio recovery: no available credential accepts audio, resending without it | model=%s parts=%d", req.Model, count)
	return true
}

// omitResponsesInputAudio replaces input_audio parts in message content and tool
// outputs with a text note. The input slice is never modified.
func omitResponsesInputAudio(payload []byte) ([]byte, int) {
	var paths []string
	itemIndex := 0
	ojson.GetBytes(payload, "input").ForEach(func(_, item ojson.Result) bool {
		for _, field := range []string{"content", "output"} {
			parts := item.Get(field)
			if !parts.IsArray() {
				continue
			}
			partIndex := 0
			parts.ForEach(func(_, part ojson.Result) bool {
				if part.Get("type").String() == "input_audio" {
					paths = append(paths, fmt.Sprintf("input.%d.%s.%d", itemIndex, field, partIndex))
				}
				partIndex++
				return true
			})
		}
		itemIndex++
		return true
	})
	out := payload
	for _, path := range paths {
		updated, err := ojson.SetRawBytes(out, path, []byte(audioOmittedPlaceholder))
		if err != nil {
			return payload, 0
		}
		out = updated
	}
	return out, len(paths)
}
