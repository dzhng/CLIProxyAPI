package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/MoeForge/moego/ojson"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

// Anthropic refuses a conversation whose history was signed for another
// organization with a 403. The refusal is about the request, not the
// credential: another credential may own the conversation, so failover
// continues, but no credential is cooled and no extra retry round is spent.
const claudeForeignHistoryMessage = "be continued in this organization"

// maxRefusedClaudeThinking bounds the remembered signatures (32 bytes each).
const maxRefusedClaudeThinking = 16384

func isClaudeForeignHistoryError(err error) bool {
	return err != nil && statusCodeFromError(err) == http.StatusForbidden &&
		strings.Contains(err.Error(), claudeForeignHistoryMessage)
}

func isClaudeForeignHistoryResultError(err *Error) bool {
	return err != nil && statusCodeFromResult(err) == http.StatusForbidden &&
		strings.Contains(err.Message, claudeForeignHistoryMessage)
}

type claudeHistoryRecoveryContextKey struct{}

// claudeHistoryRecovery resends a refused conversation once without its signed
// thinking blocks, the part of the history that is bound to an organization.
type claudeHistoryRecovery struct {
	mu       sync.Mutex
	refused  bool
	stripped bool
}

// refusedClaudeThinking remembers signatures no credential accepted, so later
// turns of the same conversation drop them without being refused again.
var refusedClaudeThinking = struct {
	sync.RWMutex
	seen map[[sha256.Size]byte]struct{}
}{seen: map[[sha256.Size]byte]struct{}{}}

func withClaudeHistoryRecovery(ctx context.Context, req *cliproxyexecutor.Request, opts *cliproxyexecutor.Options) (context.Context, *claudeHistoryRecovery) {
	if ctx == nil {
		ctx = context.Background()
	}
	recovery := &claudeHistoryRecovery{}
	if opts.SourceFormat == sdktranslator.FormatClaude {
		refusedClaudeThinking.RLock()
		known := len(refusedClaudeThinking.seen) > 0
		refusedClaudeThinking.RUnlock()
		if known {
			replaceClaudeHistory(req, opts, isRefusedClaudeThinking)
		}
	}
	return context.WithValue(ctx, claudeHistoryRecoveryContextKey{}, recovery), recovery
}

// observeClaudeHistoryRecovery records one credential's refusal.
func observeClaudeHistoryRecovery(ctx context.Context, err error) {
	if ctx == nil || !isClaudeForeignHistoryError(err) {
		return
	}
	if recovery, _ := ctx.Value(claudeHistoryRecoveryContextKey{}).(*claudeHistoryRecovery); recovery != nil {
		recovery.mu.Lock()
		recovery.refused = true
		recovery.mu.Unlock()
	}
}

// next reports whether a failed round should run again with the changed request.
func (r *claudeHistoryRecovery) next(ctx context.Context, err error, req *cliproxyexecutor.Request, opts *cliproxyexecutor.Options) bool {
	r.mu.Lock()
	refused := r.refused
	r.refused = false
	r.mu.Unlock()
	if !refused || r.stripped || ctx.Err() != nil || errors.Is(err, context.Canceled) || opts.SourceFormat != sdktranslator.FormatClaude {
		return false
	}
	count := replaceClaudeHistory(req, opts, rememberRefusedClaudeThinking)
	if count == 0 {
		return false
	}
	r.stripped = true
	logEntryWithRequestID(ctx).Warnf("claude history recovery: conversation refused by this organization, resending without signed thinking | model=%s blocks=%d", req.Model, count)
	return true
}

func replaceClaudeHistory(req *cliproxyexecutor.Request, opts *cliproxyexecutor.Options, drop func(signature string) bool) int {
	payload, count := omitClaudeThinking(req.Payload, drop)
	if count == 0 {
		return 0
	}
	if len(opts.OriginalRequest) > 0 {
		if bytes.Equal(opts.OriginalRequest, req.Payload) {
			opts.OriginalRequest = payload
		} else {
			opts.OriginalRequest, _ = omitClaudeThinking(opts.OriginalRequest, drop)
		}
	}
	req.Payload = payload
	return count
}

func isRefusedClaudeThinking(signature string) bool {
	key := sha256.Sum256([]byte(signature))
	refusedClaudeThinking.RLock()
	defer refusedClaudeThinking.RUnlock()
	_, ok := refusedClaudeThinking.seen[key]
	return ok
}

func rememberRefusedClaudeThinking(signature string) bool {
	key := sha256.Sum256([]byte(signature))
	refusedClaudeThinking.Lock()
	defer refusedClaudeThinking.Unlock()
	if len(refusedClaudeThinking.seen) >= maxRefusedClaudeThinking {
		clear(refusedClaudeThinking.seen)
	}
	refusedClaudeThinking.seen[key] = struct{}{}
	return true
}

// omitClaudeThinking removes the assistant thinking blocks whose signature (or
// redacted data) drop selects. A message left empty is removed; Anthropic
// merges the neighbouring same-role messages. The input is never modified.
func omitClaudeThinking(payload []byte, drop func(signature string) bool) ([]byte, int) {
	var paths []string
	count, messageIndex := 0, 0
	ojson.GetBytes(payload, "messages").ForEach(func(_, message ojson.Result) bool {
		content := message.Get("content")
		if message.Get("role").String() == "assistant" && content.IsArray() {
			var blocks []string
			partIndex := 0
			content.ForEach(func(_, part ojson.Result) bool {
				signature := ""
				switch part.Get("type").String() {
				case "thinking":
					signature = part.Get("signature").String()
				case "redacted_thinking":
					signature = part.Get("data").String()
				}
				if signature != "" && drop(signature) {
					blocks = append(blocks, fmt.Sprintf("messages.%d.content.%d", messageIndex, partIndex))
				}
				partIndex++
				return true
			})
			count += len(blocks)
			if len(blocks) > 0 && len(blocks) == partIndex {
				blocks = []string{fmt.Sprintf("messages.%d", messageIndex)}
			}
			paths = append(paths, blocks...)
		}
		messageIndex++
		return true
	})
	out := payload
	// Delete from the end so earlier indexes stay valid.
	for i := len(paths) - 1; i >= 0; i-- {
		updated, err := ojson.DeleteBytes(out, paths[i])
		if err != nil {
			return payload, 0
		}
		out = updated
	}
	return out, count
}
