package imageupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"go.uber.org/zap"
)

// webhook posts a short summary when a NEW update appears. The URL comes from the config file only and may carry a
// secret (ntfy topic), so it is never logged: only its host.
type webhook struct {
	url    string
	host   string
	format string
	client *http.Client
}

func newWebhook(raw, format string) *webhook {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		logger.Error("UpdateNotifyWebhook is not a valid http(s) URL, webhook disabled")
		return nil
	}

	if f := strings.ToLower(strings.TrimSpace(format)); f == "json" {
		format = "json"
	} else {
		format = "ntfy"
	}

	return &webhook{
		url: raw, host: u.Host, format: format,
		client: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 || req.URL.Host != via[0].URL.Host {
					return errors.New("webhook redirect to another host refused")
				}
				return nil
			},
		},
	}
}

func oneLine(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }

func (w *webhook) send(ctx context.Context, n Notification) {
	if w == nil {
		return
	}

	p := n.EventProperties()
	summary := fmt.Sprintf("%s: %s %s -> %s", p["app:title"], p["image:name"], p["image:current"], p["image:latest"])

	var body []byte
	headers := map[string]string{}
	if w.format == "json" {
		body, _ = json.Marshal(map[string]string{
			"event": "image-update-available", "app": p["app:name"], "title": p["app:title"], "image": p["image:name"],
			"current": p["image:current"], "latest": p["image:latest"], "kind": p["image:kind"], "message": summary,
		})
		headers["Content-Type"] = "application/json"
	} else {
		body = []byte(summary)
		headers["Title"] = oneLine("Update available: " + p["app:title"])
		headers["Tags"] = "package"
		headers["Content-Type"] = "text/plain; charset=utf-8"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(body))
	if err != nil {
		logger.Error("update webhook request failed", zap.String("host", w.host))
		return
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := w.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // url.Error would print the full URL
		}
		logger.Error("update webhook failed", zap.String("host", w.host), zap.Error(err))
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		logger.Error("update webhook rejected", zap.String("host", w.host), zap.Int("status", resp.StatusCode))
	}
}
