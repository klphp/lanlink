package services

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/klphp/lanlink/internal/mcp"
	"github.com/klphp/lanlink/internal/settings"
)

// ErrMcpStartFailed MCP 回环入口起不来（端口被占等）。
var ErrMcpStartFailed = errors.New("err.mcp.startFailed")

// McpStatus MCP 回环入口的当前状态（给界面显示）。
type McpStatus struct {
	Enabled   bool   `json:"enabled"`
	Addr      string `json:"addr"`
	ToolCount int    `json:"toolCount"`
	Clients   int    `json:"clients"`
}

// mcpHooks 可启停的 MCP 回环入口：main 注入真实实现（net.Listen + Close），
// 测试注入假实现，免得单测真占端口。
type mcpHooks struct {
	start   func() (addr string, err error)
	stop    func() error
	clients func() int
}

// mcpState MCP 入口的开关与地址（单一写入方，带锁）。
type mcpState struct {
	mu      sync.Mutex
	hooks   mcpHooks
	enabled bool
	addr    string
}

// AttachMCP 挂上 MCP 回环入口的启停实现。main 构造后调用。
// 挂上时不自动启动 —— 由 main 按初始状态调用 SetMcpEnabled 决定。
func (s *LanlinkService) AttachMCP(start func() (string, error), stop func() error, clients func() int) {
	if s == nil {
		return
	}
	s.mcp.mu.Lock()
	defer s.mcp.mu.Unlock()
	s.mcp.hooks = mcpHooks{start: start, stop: stop, clients: clients}
}

// McpStatus 当前 MCP 入口状态：开关、监听地址、工具数、已连客户端数。
// 工具数取 mcp.ToolNames 的长度，不写死。
func (s *LanlinkService) McpStatus() McpStatus {
	if s == nil {
		return McpStatus{ToolCount: len(mcp.ToolNames)}
	}
	s.mcp.mu.Lock()
	defer s.mcp.mu.Unlock()
	st := McpStatus{
		Enabled:   s.mcp.enabled,
		Addr:      s.mcp.addr,
		ToolCount: len(mcp.ToolNames),
	}
	if s.mcp.enabled && s.mcp.hooks.clients != nil {
		st.Clients = s.mcp.hooks.clients()
	}
	return st
}

// SetMcpEnabled 打开 / 关掉 MCP 回环入口。关掉时释放监听端口，地址清空；
// 打开时重新监听并把真实地址记下来。起不来时返回 ErrMcpStartFailed 带原因。
func (s *LanlinkService) SetMcpEnabled(on bool) error {
	if s == nil {
		return ErrUnavailable
	}
	s.mcp.mu.Lock()
	defer s.mcp.mu.Unlock()
	if on == s.mcp.enabled {
		return nil
	}
	if on {
		if s.mcp.hooks.start == nil {
			return fmt.Errorf("%w：MCP 入口未挂到服务层", ErrMcpStartFailed)
		}
		addr, err := s.mcp.hooks.start()
		if err != nil {
			return fmt.Errorf("%w: %w", ErrMcpStartFailed, err)
		}
		s.mcp.enabled = true
		s.mcp.addr = addr
		s.persistMcpEnabled(true)
		return nil
	}
	if s.mcp.hooks.stop != nil {
		if err := s.mcp.hooks.stop(); err != nil {
			return fmt.Errorf("%w: 关闭 MCP 入口失败：%w", ErrMcpStartFailed, err)
		}
	}
	s.mcp.enabled = false
	s.mcp.addr = ""
	s.persistMcpEnabled(false)
	return nil
}

// persistMcpEnabled 把 MCP 开关写回 settings（改了就要落盘，重启后按它启停）。
// 设置存储不可用（测试里没挂）时跳过；写盘失败只告警不静默 —— 开关本身已经生效，
// 但这个改动会在重启后丢失，必须留下痕迹。
func (s *LanlinkService) persistMcpEnabled(on bool) {
	if s.settings == nil {
		return
	}
	if _, err := s.settings.Patch(func(cur *settings.Settings) error {
		cur.McpEnabled = on
		return nil
	}); err != nil {
		slog.Warn("MCP 开关写回设置失败（重启后会回到旧值）", "mcpEnabled", on, "err", err)
	}
}

// McpTool MCP 工具清单里的一项（给界面展示用）。
type McpTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// McpTools 返回全部已注册 MCP 工具的名字与一句说明（顺序以 mcp.ToolNames 为准）。
func (s *LanlinkService) McpTools() []McpTool {
	infos := mcp.ToolInfos()
	out := make([]McpTool, 0, len(infos))
	for _, it := range infos {
		out = append(out, McpTool{Name: it.Name, Description: it.Description})
	}
	return out
}
