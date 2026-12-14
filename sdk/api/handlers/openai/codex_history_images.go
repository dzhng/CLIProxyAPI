package openai

import (
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
	log "github.com/sirupsen/logrus"
)

const codexPrunedImagePlaceholder = `{"type":"input_text","text":"[Earlier image removed by the proxy to keep this request small.]"}`

type inlineImage struct {
	path  string
	bytes int
}

// pruneCodexHistoryImages brings a request above MaxBytes back under it by
// replacing its oldest inline (data:) images with a short text note, always
// keeping the newest KeepRecent. The amount removed is rounded up to whole
// StepBytes, so as a conversation grows the cut only moves once per StepBytes
// of growth and the request prefix the upstream prompt cache sees stays the
// same in between. Everything else in the payload is left byte-for-byte as sent.
func pruneCodexHistoryImages(c *gin.Context, settings config.CodexHistoryImagePruningConfig, payload []byte) []byte {
	maxBytes, stepBytes, keep := settings.Effective()
	if maxBytes <= 0 || len(payload) <= maxBytes {
		return payload
	}
	var images []inlineImage
	collectInlineImages(ojson.GetBytesNoCopy(payload, "input"), "input", &images)
	if len(images) <= keep {
		return payload
	}
	excess := len(payload) - maxBytes
	need := (excess + stepBytes - 1) / stepBytes * stepBytes

	doc := ojson.NewDoc(payload)
	removed, freed := 0, 0
	for _, image := range images[:len(images)-keep] {
		if freed >= need {
			break
		}
		if errSet := doc.SetRaw(image.path, codexPrunedImagePlaceholder); errSet != nil {
			log.Warnf("codex history image pruning failed, sending request unchanged: %v", errSet)
			return payload
		}
		removed++
		freed += image.bytes - len(codexPrunedImagePlaceholder)
	}
	pruned := doc.Bytes()
	requestID := ""
	if c != nil {
		requestID = logging.GetGinRequestID(c)
	}
	log.WithField("request_id", requestID).Infof("codex history images pruned | removed=%d kept=%d bytes=%d->%d", removed, len(images)-removed, len(payload), len(pruned))
	return pruned
}

// collectInlineImages appends, in document order, every input_image object
// under value whose image_url is a data: URL. Images sit in message content and
// inside tool-call outputs, so the walk is recursive.
func collectInlineImages(value ojson.Result, path string, images *[]inlineImage) {
	switch {
	case value.IsObject():
		if value.Get("type").String() == "input_image" && isInlineImageURL(value.Get("image_url")) {
			*images = append(*images, inlineImage{path: path, bytes: len(value.Raw)})
			return
		}
		value.ForEach(func(key, child ojson.Result) bool {
			if child.IsObject() || child.IsArray() {
				collectInlineImages(child, path+"."+ojson.Escape(key.String()), images)
			}
			return true
		})
	case value.IsArray():
		index := 0
		value.ForEach(func(_, child ojson.Result) bool {
			if child.IsObject() || child.IsArray() {
				collectInlineImages(child, path+"."+strconv.Itoa(index), images)
			}
			index++
			return true
		})
	}
}

func isInlineImageURL(imageURL ojson.Result) bool {
	if imageURL.IsObject() {
		imageURL = imageURL.Get("url")
	}
	return strings.HasPrefix(imageURL.String(), "data:")
}
