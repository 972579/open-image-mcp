package stdio

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/972579/open-image-mcp/internal/config"
	"github.com/972579/open-image-mcp/internal/mcpserver"
	"github.com/972579/open-image-mcp/internal/storage"
	"github.com/972579/open-image-mcp/internal/testutil"
)

// TestMain lets the test binary stand in for genimage: started with a stdio
// subcommand and the marker variable it runs the real command, so tests cover
// both processes, their pipes and their signals.
func TestMain(m *testing.M) {
	if os.Getenv("GENIMAGE_STDIO_TEST") == "1" && len(os.Args) > 1 {
		switch os.Args[1] {
		case "stdio":
			os.Exit(Run(os.Args[2:], func() int { return 99 })) // tests must not fall back
		case WorkerCommand:
			os.Exit(Worker(config.LoadOptions{}))
		}
	}
	os.Exit(m.Run())
}

// home is an isolated user directory for one server.
type home struct {
	dir string
	cfg config.Config
}

// newHome creates a user directory whose config has one provider, u, serving
// gpt-image-2.
func newHome(t *testing.T, u *testutil.Upstream) *home {
	t.Helper()
	h := &home{dir: t.TempDir(), cfg: config.Default()}
	h.cfg.Defaults.Model = "gpt-image-2"
	h.cfg.Defaults.OutputDir = filepath.Join(h.dir, "out")
	h.cfg.Providers = []config.Provider{{
		Name: "fake", Dialect: "openai", BaseURL: u.BaseURL(), APIKey: "sk-fake-1234567890", Enabled: true,
		Models: []config.Model{{ID: "gpt-image-2", Generate: true, Edit: true}},
	}}
	h.save(t)
	return h
}

// path returns a file in the app's data directory.
func (h *home) path(name string) string { return filepath.Join(h.dir, ".gen-openai-image", name) }

// save writes h.cfg as the app does.
func (h *home) save(t *testing.T) {
	t.Helper()
	if err := config.Save(h.path("config.yaml"), h.cfg); err != nil {
		t.Fatal(err)
	}
}

// command returns the "genimage stdio" command for this home, without the
// developer's own configuration variables.
func (h *home) command() *exec.Cmd {
	cmd := exec.Command(os.Args[0], "stdio")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "OPENAI_") && !strings.HasPrefix(kv, "GENIMAGE_") && !strings.HasPrefix(kv, "DEFAULT_MODEL=") && !strings.HasPrefix(kv, "OUTPUT_DIR=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GENIMAGE_STDIO_TEST=1", "HOME="+h.dir, "USERPROFILE="+h.dir)
	return cmd
}

// waitUntil polls ok for up to 20 seconds and fails the test with what when it
// never holds.
func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for: " + what)
		}
	}
}

// ended reports whether the worker logged the end of its session, which it
// does after the last image was saved.
func (h *home) ended() bool {
	data, _ := os.ReadFile(h.path("logs/app.log"))
	return strings.Contains(string(data), "MCP stdio session ended")
}

// TestSession runs a whole client session through both processes: list the
// tools, generate an image, pick up a config change saved by the app, keep the
// last good config when the file is broken, and disconnect.
func TestSession(t *testing.T) {
	t.Parallel()
	u := testutil.NewUpstream()
	defer u.Close()
	h := newHome(t, u)
	ctx := context.Background()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, &mcp.CommandTransport{Command: h.command()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 7 {
		t.Fatalf("tools: %+v %v", tools, err)
	}

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": "一只猫"}})
	if err != nil || res.IsError {
		t.Fatalf("generate_image: %v %+v", err, res)
	}
	var img mcpserver.ImageResult
	decode(t, res.StructuredContent, &img)
	if len(img.Images) != 1 {
		t.Fatalf("result: %+v", img)
	}
	if _, err := os.Stat(img.Images[0].Path); err != nil {
		t.Errorf("image not on disk: %v", err)
	}

	models := func() int {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_models"})
		if err != nil || res.IsError {
			t.Fatalf("list_models: %v %+v", err, res)
		}
		var out mcpserver.ListModelsOutput
		decode(t, res.StructuredContent, &out)
		return len(out.Models)
	}
	if n := models(); n != 1 {
		t.Fatalf("%d models before the change, want 1", n)
	}
	h.cfg.Providers[0].Models = append(h.cfg.Providers[0].Models, config.Model{ID: "flux-dev", Generate: true})
	h.save(t)
	if n := models(); n != 2 {
		t.Errorf("%d models after the config was saved, want 2", n)
	}
	if err := os.WriteFile(h.path("config.yaml"), []byte("providers: [broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := models(); n != 2 {
		t.Errorf("%d models with a broken config file, want the previous 2", n)
	}

	if err := cs.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	waitUntil(t, "the session to end", h.ended)
}

// TestImageSurvivesClientExit checks that an image still being generated when
// the client goes away is saved, however the client ends its server: closing
// stdin and waiting, a termination signal, or killing the process.
func TestImageSurvivesClientExit(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(cmd *exec.Cmd, stdin io.Closer) error{
		"close stdin": func(_ *exec.Cmd, stdin io.Closer) error { return stdin.Close() },
		"terminate":   func(cmd *exec.Cmd, _ io.Closer) error { return cmd.Process.Signal(syscall.SIGTERM) },
		"kill":        func(cmd *exec.Cmd, stdin io.Closer) error { stdin.Close(); return cmd.Process.Kill() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if name == "terminate" && runtime.GOOS == "windows" {
				t.Skip("Windows has no termination signal")
			}
			release := make(chan struct{})
			u := testutil.NewUpstream()
			defer u.Close()
			u.Handler = func(int, testutil.Request) (int, any) {
				<-release
				return 200, testutil.B64Response(1)
			}
			h := newHome(t, u)
			cmd := h.command()
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, &mcp.IOTransport{Reader: stdout, Writer: stdin}, nil)
			if err != nil {
				t.Fatal(err)
			}
			go cs.CallTool(ctx, &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": "一只猫"}})
			waitUntil(t, "the upstream request", func() bool { return len(u.Requests()) == 1 })

			if err := leave(cmd, stdin); err != nil {
				t.Fatal(err)
			}
			if name != "close stdin" {
				// The process the client knows must go at once, not after the image.
				exited := make(chan struct{})
				go func() { _ = cmd.Wait(); close(exited) }()
				select {
				case <-exited:
				case <-time.After(5 * time.Second):
					t.Error("the client's process did not exit")
				}
			}
			if h.ended() {
				t.Fatal("the worker gave up on the running image")
			}
			close(release)
			waitUntil(t, "the worker to finish", h.ended)
			total, recs, err := storage.New(h.path("history.jsonl")).List(storage.Query{})
			if err != nil || total != 1 {
				t.Fatalf("%d images in history, want 1 (err %v)", total, err)
			}
			if _, err := os.Stat(recs[0].Path); err != nil {
				t.Errorf("image not saved: %v", err)
			}
			if name == "close stdin" {
				if err := cmd.Wait(); err != nil {
					t.Errorf("exit: %v", err)
				}
			}
		})
	}
}

// TestImageSurvivesClosedOutput checks that an image is saved when the client
// stops reading while its stdin is still open: the progress message sent just
// before saving then hits a closed pipe, which would end a Go process that
// does not ignore SIGPIPE.
func TestImageSurvivesClosedOutput(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	u := testutil.NewUpstream()
	defer u.Close()
	u.Handler = func(int, testutil.Request) (int, any) {
		<-release
		return 200, testutil.B64Response(1)
	}
	h := newHome(t, u)
	cmd := h.command()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	// An *os.File keeps exec from copying the output, so closing r really
	// closes the only reader.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = w
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	for _, line := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"generate_image","arguments":{"prompt":"一只猫"},"_meta":{"progressToken":"p"}}}`,
	} {
		if _, err := io.WriteString(stdin, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, "the upstream request", func() bool { return len(u.Requests()) == 1 })
	r.Close()
	close(release)
	waitUntil(t, "the image", func() bool {
		total, _, err := storage.New(h.path("history.jsonl")).List(storage.Query{})
		return err == nil && total == 1
	})
	stdin.Close()
	waitUntil(t, "the worker to finish", h.ended)
	_ = cmd.Wait() // a broken session ends with exit code 1
}

// decode converts structured tool output into out.
func decode(t *testing.T, in, out any) {
	t.Helper()
	data, err := json.Marshal(in)
	if err == nil {
		err = json.Unmarshal(data, out)
	}
	if err != nil {
		t.Fatal(err)
	}
}
