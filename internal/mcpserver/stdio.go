package mcpserver

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/972579/open-image-mcp/internal/engine"
)

// stdioDrainLimit caps how long ServeStdio waits for running image jobs after
// the client has gone. Every job ends by itself (request.timeout and
// max_retries bound it); the cap only stops an unusual configuration from
// keeping an orphaned process around.
const stdioDrainLimit = 15 * time.Minute

// ServeStdio serves the image tools to one MCP client over newline-delimited
// JSON on in and out, until the client disconnects (end of input) or ctx is
// done. It then waits for image jobs still running, up to stdioDrainLimit, so
// images the client no longer waits for are still saved to disk and history.
// in and out are closed when the session ends, before that wait.
//
// Nothing else may write to out: any other output breaks the protocol.
//
// ctx ends the session early (a termination signal) but not the wait for
// jobs; eng runs the tools; onCall is told each tool's name before it runs
// and may be nil. It returns nil after a normal disconnect or a cancelled
// ctx, or the error that broke the session.
func ServeStdio(ctx context.Context, eng *engine.Engine, in io.ReadCloser, out io.WriteCloser, onCall func(tool string)) error {
	srv, err := NewServer(eng, onCall)
	if err != nil {
		return err
	}
	log := eng.Logger()
	log.Info("MCP stdio session started")
	err = srv.Run(ctx, &mcp.IOTransport{Reader: in, Writer: out, MaxLineLength: maxMessageBytes})
	if errors.Is(err, context.Canceled) {
		err = nil
	}
	if err != nil {
		log.Warn("MCP stdio session broke", "error", err.Error())
	}

	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stdioDrainLimit)
	defer cancel()
	start := time.Now()
	if left := eng.Drain(dctx); left > 0 {
		log.Warn("giving up on image jobs still running after the client left", "jobs", left, "waited", stdioDrainLimit)
	}
	log.Info("MCP stdio session ended", "waited_for_jobs", time.Since(start).Round(time.Millisecond))
	return err
}
