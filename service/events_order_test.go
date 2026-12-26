package service

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IceWhaleTech/CasaOS-AppManagement/common"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"gotest.tools/v3/assert"
)

// An app's events must reach the message bus in order: progress published after -end brings the dashboard card back.
func TestPullProgressIsPublishedBeforeReturn(t *testing.T) {
	logger.LogInitConsoleOnly()

	// the path external.PublishEventInSocket is hardcoded to
	const socket = "/tmp/message-bus.sock"
	if _, err := os.Stat(socket); err == nil {
		t.Skip("a message bus is listening on " + socket)
	}
	listener, err := net.Listen("unix", socket)
	assert.NilError(t, err)

	var published atomic.Pointer[string]
	server := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { // nolint: gosec
		body, _ := io.ReadAll(r.Body)
		time.Sleep(200 * time.Millisecond)
		b := string(body)
		published.Store(&b)
	})}
	go server.Serve(listener) // nolint: errcheck
	defer server.Close()

	previous := MyService
	MyService = &store{} // only has to be non-nil
	defer func() { MyService = previous }()

	ctx := common.WithProperties(context.Background(), map[string]string{})
	stream := io.NopCloser(strings.NewReader(`{"status":"Pulling fs layer"}{"status":"Pull complete"}`))

	assert.NilError(t, pullImageProgress(ctx, stream, "UPDATE", 1, 1))
	assert.Assert(t, published.Load() != nil, "still unpublished when the pull returned")
	// the first message comes before any layer is known: 0, not 0/0
	assert.Equal(t, *published.Load(), `{"app:progress":"0"}`)
}
