package cliproxy

import (
	"context"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// codexQuotaProbeInterval spaces out usage reads for one blocked credential.
const codexQuotaProbeInterval = 10 * time.Minute

// codexUsageURL is the read-only usage endpoint the management console's quota
// page reads; tests point it at a local server.
var codexUsageURL = "https://chatgpt.com/backend-api/wham/usage"

// probeCodexQuotas notices early limit resets. A quota cooldown lasts until the
// reset time the upstream error announced, and the stored plan snapshot only
// refreshes from responses, which a credential that is never picked does not
// get. When OpenAI resets limits early, such a credential would stay idle
// until that announced time. For each Codex credential in that state, this
// reads the usage endpoint at most every codexQuotaProbeInterval, stores the
// fresh snapshot, and releases the cooldown once usage says requests are
// allowed again. It only sends GET requests.
func (s *Service) probeCodexQuotas(ctx context.Context, probed map[string]time.Time) {
	if s == nil || s.coreManager == nil {
		return
	}
	now := time.Now()
	seen := make(map[string]bool)
	for _, auth := range s.coreManager.List() {
		if auth == nil || !strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") {
			continue
		}
		seen[auth.ID] = true
		if !coreauth.QuotaProbeWanted(auth, now) {
			continue
		}
		if last, ok := probed[auth.ID]; ok && now.Sub(last) < codexQuotaProbeInterval {
			continue
		}
		probed[auth.ID] = now
		label := coreauth.ShortAuthLabel(auth)
		body, errGet := s.codexBackendGet(ctx, auth, codexUsageURL)
		if errGet != nil {
			log.Debugf("codex quota probe: fetch failed | auth=%s err=%v", label, errGet)
			continue
		}
		headers, recovered := helps.ParseCodexUsageProbe(body)
		released, errApply := s.coreManager.ApplyQuotaProbe(ctx, auth.ID, headers, recovered)
		switch {
		case errApply != nil:
			log.Warnf("codex quota probe: release failed | auth=%s err=%v", label, errApply)
		case released:
			log.Infof("codex quota probe: cooldown released, usage shows quota available | auth=%s", label)
		default:
			log.Debugf("codex quota probe | auth=%s recovered=%t", label, recovered)
		}
	}
	for id := range probed {
		if !seen[id] {
			delete(probed, id)
		}
	}
}
