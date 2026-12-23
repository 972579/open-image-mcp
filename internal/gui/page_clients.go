package gui

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/972579/open-image-mcp/internal/clientcfg"
	"github.com/972579/open-image-mcp/internal/config"
	"github.com/972579/open-image-mcp/internal/mcpserver"
)

// How a client connects, as offered on the client-config page.
const (
	connectStdio = "免开应用（stdio）"
	connectHTTP  = "HTTP 服务"
)

// connects lists the connection choices, the recommended one first.
var connects = []string{connectStdio, connectHTTP}

// clientsPage is the client-config page's cached state: the snippets are
// regenerated only when the connection or its settings change.
type clientsPage struct {
	tab      string
	connect  string // connectStdio or connectHTTP
	key      string
	snippets []clientcfg.Snippet
	lines    [][]string
	names    []string
}

// refresh rebuilds the snippets when info changed since last time. There is no
// return value.
//
// info describes the server the snippets are for.
func (p *clientsPage) refresh(info clientcfg.Info) {
	key := strings.Join(append([]string{p.connect, info.URL, info.Token, info.Command}, info.Args...), "\x00")
	if key == p.key {
		return
	}
	p.key = key
	p.snippets = clientcfg.All(info)
	p.lines = make([][]string, len(p.snippets))
	p.names = make([]string, len(p.snippets))
	for i, s := range p.snippets {
		p.lines[i] = splitLines(s.Body)
		p.names[i] = s.Client
	}
}

// clientInfo describes the server for the chosen connection: this program
// started with "stdio" (plus --config when the app itself uses a config file
// in another place, so both read the same settings), or the HTTP endpoint from
// the effective server settings.
func (m *model) clientInfo() clientcfg.Info {
	loaded := m.core.Loaded()
	if m.clients.connect == connectStdio {
		if exe, err := os.Executable(); err == nil {
			args := []string{"stdio"}
			if path, err := filepath.Abs(loaded.Path); err == nil && path != config.DefaultConfigPath() {
				args = append(args, "--config", path)
			}
			return clientcfg.Info{Name: "gen-image", Stdio: true, Command: exe, Args: args}
		}
	}
	eff := loaded.Effective.Server
	return clientcfg.Info{Name: "gen-image", URL: mcpserver.EndpointURL(eff), Token: eff.AuthToken}
}

// clientsPage shows ready-to-paste MCP configs for each client: for stdio,
// where the client starts this program itself, or for the HTTP server, with a
// reminder to start it when it is not running.
func (m *model) clientsPage(c ui.C) {
	theme := c.Theme()
	info := m.clientInfo()
	m.clients.refresh(info)
	scaffold(c, "客户端配置", "把下面的配置加到对应客户端即可使用。免开应用（stdio）由客户端自动启动；HTTP 服务需要本应用保持运行，地址和 Token 来自当前设置。", func() {
		ui.Choice(c, &m.clients.connect, connects, nil)
		if !info.Stdio && m.status.State != mcpserver.StateRunning {
			ui.Row(c).FillWidth().Gap(8).Items(ui.Center).Pad(12).Radius(theme.Metrics.RadiusControl).Background(theme.Muted).Children(func() {
				badge(c, toneWarning, "服务未启动")
				ui.Text(c, "客户端连接前请先在「服务」页启动 MCP 服务。").Grow(1)
				if ui.Button(c, "启动服务").Small().Clicked() {
					m.startServer()
				}
			})
		}
		ui.Tabs(c, &m.clients.tab, m.clients.names, nil)
		for i, s := range m.clients.snippets {
			if s.Client != m.clients.tab {
				continue
			}
			body, lines := s.Body, m.clients.lines[i]
			card(c.Key(s.Client), "", func() {
				ui.Row(c).FillWidth().Gap(8).Items(ui.Center).Children(func() {
					ui.Text(c, s.Client).Weight(gfx.WeightMedium)
					badge(c, toneNeutral, s.Language)
					ui.Spacer(c)
					if ui.Button(c, "复制").Clicked() {
						m.copy(body, s.Client+" 配置已复制")
					}
				})
				if s.File != "" {
					ui.Row(c).FillWidth().Gap(8).Items(ui.Center).Children(func() {
						ui.Text(c, "配置文件").Muted().FontSize(theme.Metrics.FontSizeS)
						ui.Text(c, s.File).Mono().FontSize(12).Grow(1).Ellipsis()
						if ui.Button(c, labelReveal).Small().Ghost().Clicked() {
							m.revealConfigFile(s.File)
						}
					})
				}
				codeBlock(c, lines)
				for _, n := range s.Notes {
					ui.Paragraph(c, "• "+n, 3).Muted().FontSize(theme.Metrics.FontSizeS)
				}
			})
		}
		card(c, "验证连接", func() {
			if info.Stdio {
				ui.Paragraph(c, "可用 MCP Inspector 检查：npx @modelcontextprotocol/inspector "+info.CommandLine()+"。也可以直接在客户端里说「列出可用的图像模型」，能返回模型列表就说明已连上。", 6).Muted()
				return
			}
			ui.Paragraph(c, "可用 MCP Inspector 检查服务：npx @modelcontextprotocol/inspector，传输方式选 Streamable HTTP，地址填 "+info.URL+"（有 Token 时在 Authorization 头填 Bearer <token>）。也可以在「调试台」选择「经由 MCP 服务」做一次端到端调用。", 4).Muted()
		})
	})
}

// revealConfigFile shows a client's config file in the file browser, or its folder when
// the file does not exist yet.
func (m *model) revealConfigFile(path string) {
	p := expandClientPath(path)
	if _, err := statPath(p); err != nil {
		p = parentDir(p)
	}
	m.reveal(p)
}
