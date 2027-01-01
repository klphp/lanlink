package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/klphp/lanlink/internal/clipboard"
	"github.com/klphp/lanlink/internal/discovery"
	"github.com/klphp/lanlink/internal/input"
	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/remote"
	"github.com/klphp/lanlink/internal/screenshot"
	"github.com/klphp/lanlink/internal/settings"
	"github.com/klphp/lanlink/internal/shared"
	"github.com/klphp/lanlink/internal/transfer"
)

// 错误码统一走 err.<域>.<名字>：前端按前缀识别，文案不参与判断。
var (
	// ErrUnavailable 某层后端没起来（启动时初始化失败），该功能暂不可用。
	ErrUnavailable = errors.New("err.lanlink.unavailable")
	// ErrSettingsUnavailable 本机设置存储不可用。
	ErrSettingsUnavailable = errors.New("err.settings.unavailable")
	// ErrSettingsReadFailed 读设置失败（文件损坏或取值不合法）。
	ErrSettingsReadFailed = errors.New("err.settings.readFailed")
	// ErrSettingsUpdateFailed 写设置失败（取值不合法或写盘失败，原因里点名字段）。
	ErrSettingsUpdateFailed = errors.New("err.settings.updateFailed")
	// ErrDeviceNotPaired 目标设备不在配对记录里。
	ErrDeviceNotPaired = errors.New("err.pair.notPaired")
	// ErrClipboardNotFound 剪贴板条目不存在（或已被删掉）。
	ErrClipboardNotFound = errors.New("err.clipboard.notFound")
	// ErrClipboardDeleteFailed 删除剪贴板条目失败。
	ErrClipboardDeleteFailed = errors.New("err.clipboard.deleteFailed")
	// ErrClipboardClearFailed 清空剪贴板历史失败。
	ErrClipboardClearFailed = errors.New("err.clipboard.clearFailed")
	// ErrClipboardLockFailed 锁定 / 解锁剪贴板条目失败。
	ErrClipboardLockFailed = errors.New("err.clipboard.lockFailed")
	// ErrClipboardLimitFailed 把新的剪贴板条数上限应用到历史失败。
	ErrClipboardLimitFailed = errors.New("err.clipboard.limitFailed")
	// ErrSendFailed 发送文件失败（具体原因由 transfer 带回）。
	ErrSendFailed = errors.New("err.transfer.sendFailed")
	// ErrSharedUnavailable 共享目录存储不可用。
	ErrSharedUnavailable = errors.New("err.shared.unavailable")
	// ErrSharedListFailed 读共享目录列表失败。
	ErrSharedListFailed = errors.New("err.shared.listFailed")
	// ErrSharedUpdateFailed 增 / 改 / 删共享目录失败（原因里点名路径或字段）。
	ErrSharedUpdateFailed = errors.New("err.shared.updateFailed")
	// ErrSharedPickFailed 打开系统目录选择框失败（不是用户取消）。
	ErrSharedPickFailed = errors.New("err.shared.pickFailed")
)

// Device 界面看的一台设备：发现层的在线状态 + 配对记录的状态合并成一条。
type Device struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Addr     string    `json:"addr"`
	Online   bool      `json:"online"`
	Paired   bool      `json:"paired"`
	LastSeen time.Time `json:"lastSeen"`
}

// LanlinkService 后端四层（设置 / 发现 / 剪贴板 / 发送文件）给前端的门面。
//
// 只持有 main 已经构造好的同一批实例，方法都是转调 —— 不在这里另开第二个
// Store，也不直接读写 JSON 文件，否则界面和后台会各持一份状态。
type LanlinkService struct {
	settings *settings.Store
	disc     *discovery.Discovery
	clip     *clipboard.Store
	syncer   *clipboard.Syncer
	sender   *transfer.Sender
	peers    *pair.Peers

	// 配对（同一批实例，main 在构造后 AttachPairing 挂上）。
	ident *pair.Identity
	// pairing 本机配对服务端（持有待用配对码并监听配对端口）。
	pairing *pair.Pairing
	// pairAddr 配对地址覆盖（测试用 host:port）：空则从发现层取 host。
	pairAddr string
	// trustPort 本机可信通道实际监听端口（随配对请求告诉对方；0 = 默认端口）。
	trustPort int
	// fallbackName 设置里 deviceName 留空时的本机显示名（启动时算好的 hostname）。
	fallbackName string

	// remote 跨机截屏发起方（走可信通道）；shot 本机截屏服务（暂存给后续方法用）。
	remote *remote.Client
	shot   *screenshot.Service

	// inject 跨机键鼠注入发起方（走可信通道 input.event）。
	inject *input.Client

	// ctl 本机作为控制端时的键鼠采集状态（同一时刻只控制一台设备）。
	ctl controlState

	// sharedStore 本机共享目录表（唯一写入方）；main 构造后 AttachShared 挂上。
	sharedStore *shared.Store

	// mcp MCP 回环入口的开关与状态（main 构造后 AttachMCP 挂上启停实现）。
	mcp mcpState

	// autoStart 开机自启动的注册 / 卸载（main 构造后 AttachAutoStart 挂上）。
	// 注入回调而不是直接调包，是因为它要写系统登录项，测试得能替换。
	autoStart func(enabled bool) error

	// remoteTarget 托盘「远程设置」选中的目标设备（前端 mount/收到事件时取走）。
	remoteTarget remoteTargetState

	// peerNotify 本机配置变更后通知已配对设备的去抖器（只在后台 goroutine 发送）。
	peerNotify settingsNotifierState

	// emitHook 测试用的事件记录钩子（nil = 走 app.Event.Emit）。
	emitHook func(name string, payload any)

	// remoteShared 托盘对方组「共享目录」选中的目标设备（前端 mount/收到事件时取走）。
	remoteShared remoteSharedTargetState

	// mountErr 挂载失败 / 不支持的提示（托盘点目录触发，由前端取走并翻译显示）。
	mountErr mountErrState

	// live 已配对设备的主动存活兜底（main 构造后 AttachLiveness 挂上 pair.Liveness.Alive）。
	// mDNS 收不到应答时（Windows 实测），已配对设备靠它仍能显示在线；nil 时不启用。
	live func(id string) bool
}

// AttachLiveness 挂上主动存活探测（已配对设备直连 identify 通过、且未过 TTL）。
func (s *LanlinkService) AttachLiveness(fn func(id string) bool) {
	if s == nil {
		return
	}
	s.live = fn
}

// AttachAutoStart 挂上开机自启动的注册 / 卸载回调（main 构造后调用）。
func (s *LanlinkService) AttachAutoStart(fn func(enabled bool) error) {
	if s == nil {
		return
	}
	s.autoStart = fn
}

// SetTrustPort 告诉服务本机可信通道实际监听端口（端口回退后与默认端口不同）。
func (s *LanlinkService) SetTrustPort(port int) {
	if s == nil {
		return
	}
	s.trustPort = port
}

// AttachPairing 挂上配对所需的本机身份、配对服务端与回退显示名。
// 与构造分两步是为了不动已有构造签名（老调用方与测试不受影响）。
func (s *LanlinkService) AttachPairing(ident *pair.Identity, pairing *pair.Pairing, fallbackName string) {
	if s == nil {
		return
	}
	s.ident = ident
	s.pairing = pairing
	s.fallbackName = fallbackName
}

// AttachScreenshot 挂上跨机截屏发起方与本机截屏服务（main 构造后调用）。
func (s *LanlinkService) AttachScreenshot(shot *screenshot.Service, rc *remote.Client) {
	if s == nil {
		return
	}
	s.shot = shot
	s.remote = rc
}

// AttachShared 挂上本机共享目录表（main 构造后调用）。
func (s *LanlinkService) AttachShared(st *shared.Store) {
	if s == nil {
		return
	}
	s.sharedStore = st
}

// SharedDir 一条共享目录（给界面用）。
type SharedDir struct {
	Path   string `json:"path"`
	Access string `json:"access"`
}

// ListSharedDirs 列出本机共享目录与权限。
func (s *LanlinkService) ListSharedDirs() ([]SharedDir, error) {
	if s == nil || s.sharedStore == nil {
		return nil, ErrSharedUnavailable
	}
	ents, err := s.sharedStore.List()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSharedListFailed, err)
	}
	out := make([]SharedDir, 0, len(ents))
	for _, e := range ents {
		out = append(out, SharedDir{Path: e.Path, Access: e.Access})
	}
	return out, nil
}

// AddSharedDir 新增一条共享目录。路径必须 ~/ 开头且是存在的目录，access 取 ro/rw/modify。
func (s *LanlinkService) AddSharedDir(path string, access string) error {
	if s == nil || s.sharedStore == nil {
		return ErrSharedUnavailable
	}
	if err := s.sharedStore.Add(path, access); err != nil {
		return fmt.Errorf("%w: %w", ErrSharedUpdateFailed, err)
	}
	return nil
}

// RemoveSharedDir 删掉一条共享目录（只动本机表，不删磁盘上的目录）。
func (s *LanlinkService) RemoveSharedDir(path string) error {
	if s == nil || s.sharedStore == nil {
		return ErrSharedUnavailable
	}
	if err := s.sharedStore.Remove(path); err != nil {
		return fmt.Errorf("%w: %w", ErrSharedUpdateFailed, err)
	}
	return nil
}

// SetSharedDirAccess 改一条共享目录的对外权限（ro/rw/modify）。
func (s *LanlinkService) SetSharedDirAccess(path string, access string) error {
	if s == nil || s.sharedStore == nil {
		return ErrSharedUnavailable
	}
	if err := s.sharedStore.SetAccess(path, access); err != nil {
		return fmt.Errorf("%w: %w", ErrSharedUpdateFailed, err)
	}
	return nil
}

// PickSharedDir 弹出系统目录选择框，返回选中的目录（家目录内 ~/ 写法，家目录外为本机绝对路径）。
//
// 用户取消返回 ("", nil)，界面不报错。对话框依赖 Wails 应用已就绪：
// application.Get() 为 nil 时返回 err.shared.unavailable，不 panic。
func (s *LanlinkService) PickSharedDir() (string, error) {
	if s == nil {
		return "", ErrSharedUnavailable
	}
	return pickDirectory("选择要共享的目录")
}

// PickReceiveDir 弹出系统目录选择框，返回选中的接收文件目录（口径同 PickSharedDir）。
func (s *LanlinkService) PickReceiveDir() (string, error) {
	if s == nil {
		return "", ErrSettingsUnavailable
	}
	return pickDirectory("选择接收文件的保存位置")
}

// PickScreenshotDir 弹出系统目录选择框，返回选中的截图保存位置（口径同 PickSharedDir）。
func (s *LanlinkService) PickScreenshotDir() (string, error) {
	if s == nil {
		return "", ErrSettingsUnavailable
	}
	return pickDirectory("选择截图保存位置")
}

// PickSendFiles 弹出多选文件框，返回选中的文件绝对路径列表。
//
// 用户取消返回 (nil, nil)。托盘菜单（accessory 形态）里弹对话框必须挂到宿主
// 窗口（AttachToWindow），否则不前置。宿主窗口由托盘回调先经
// resolveHostWindow 取好、用 SetSendFilesHost 写进来（见 sendfiles.go）；
// 没写就用当前窗口兜底。
func (s *LanlinkService) PickSendFiles() ([]string, error) {
	if s == nil {
		return nil, ErrUnavailable
	}
	return openSendFileDialog(currentSendFilesHost())
}

// pickDirectory 系统目录选择框的公共实现：用户取消返回 ("", nil)，路径转成
// 家目录内 ~/ 写法或家目录外的本机绝对路径。
func pickDirectory(title string) (string, error) {
	app := application.Get()
	if app == nil {
		return "", ErrSharedUnavailable
	}
	dlg := app.Dialog.OpenFile()
	dlg.CanChooseDirectories(true)
	dlg.CanChooseFiles(false)
	dlg.SetTitle(title)
	// 应用是托盘形态（accessory），不挂窗口的话对话框可能不前置
	if w := app.Window.Current(); w != nil {
		dlg.AttachToWindow(w)
	}
	abs, err := dlg.PromptForSingleSelection()
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "cancel") {
			return "", nil
		}
		return "", fmt.Errorf("%w: %w", ErrSharedPickFailed, err)
	}
	if strings.TrimSpace(abs) == "" {
		return "", nil
	}
	return shared.ToHomePath(abs)
}

// Display 对方设备的一块显示器（服务层视图，供界面用）。
type Display struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Primary bool    `json:"primary"`
	Scale   float64 `json:"scale"`
}

// RemoteDisplays 取对方设备的显示器列表（走可信通道 screen.displays）。
func (s *LanlinkService) RemoteDisplays(deviceID string) ([]Display, error) {
	if s == nil || s.remote == nil || s.peers == nil {
		return nil, ErrUnavailable
	}
	id := strings.TrimSpace(deviceID)
	peer, ok := s.peers.Get(id)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrDeviceNotPaired, id)
	}
	ds, err := s.remote.Displays(context.Background(), peer)
	if err != nil {
		return nil, err
	}
	out := make([]Display, 0, len(ds))
	for _, d := range ds {
		out = append(out, Display{ID: d.ID, Name: d.Name, Width: d.Width, Height: d.Height, Primary: d.Primary})
	}
	return out, nil
}

// CaptureRemote 让 deviceID 那台设备截取它的 displayID 屏幕，保存到本机
// screenshotDir，返回保存路径。对方操作权限为禁止 / 未授权 / 全黑帧时
// 原样返回 err.screenshot.* 错误码（文案含原因），不当成功。
func (s *LanlinkService) CaptureRemote(deviceID string, displayID string) (string, error) {
	if s == nil || s.remote == nil || s.peers == nil {
		return "", ErrUnavailable
	}
	id := strings.TrimSpace(deviceID)
	peer, ok := s.peers.Get(id)
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrDeviceNotPaired, id)
	}
	path, err := s.remote.Capture(context.Background(), peer, displayID)
	if err != nil {
		return "", err
	}
	return path, nil
}

// NewLanlinkService 构造门面。各参数允许为 nil（对应功能在启动时没起来），
// 调用该功能的方法会返回 err.lanlink.unavailable。
func NewLanlinkService(
	st *settings.Store,
	disc *discovery.Discovery,
	clip *clipboard.Store,
	syncer *clipboard.Syncer,
	sender *transfer.Sender,
	peers *pair.Peers,
) *LanlinkService {
	return &LanlinkService{
		settings: st,
		disc:     disc,
		clip:     clip,
		syncer:   syncer,
		sender:   sender,
		peers:    peers,
	}
}

// GetSettings 读本机设置（走 settings.Store，文件坏了由它报错，不重置）。
func (s *LanlinkService) GetSettings() (settings.Settings, error) {
	if s == nil || s.settings == nil {
		return settings.Default(), ErrSettingsUnavailable
	}
	v, err := s.settings.Get()
	if err != nil {
		return v, fmt.Errorf("%w: %w", ErrSettingsReadFailed, err)
	}
	return v, nil
}

// UpdateSettings 整体保存本机设置。取值校验由后端做（前端不重复校验），
// 校验失败时错误里点名是哪个字段。
//
// 剪贴板条数固定 99（不再随设置变），这里仍同步一次上限，
// 免得运行中的历史队列用的还是旧值。
func (s *LanlinkService) UpdateSettings(v settings.Settings) error {
	if s == nil || s.settings == nil {
		return ErrSettingsUnavailable
	}
	prev, gerr := s.settings.Get()
	if err := s.settings.Set(v); err != nil {
		return fmt.Errorf("%w: %w", ErrSettingsUpdateFailed, err)
	}
	// 开机自启动：值变了才动系统注册，失败原样带回（err.autostart.*），不吞。
	if s.autoStart != nil && gerr == nil && prev.AutoStart != v.AutoStart {
		if err := s.autoStart(v.AutoStart); err != nil {
			// 系统注册没改成，把设置回滚回原值，免得界面显示「已开启」但实际没注册。
			if rerr := s.settings.Set(prev); rerr != nil {
				return fmt.Errorf("%w（回滚设置也失败：%v）", err, rerr)
			}
			return err
		}
	}
	if s.clip != nil {
		// 剪贴板条数固定 99（settings.FixedClipboardLimit）：写死的值，不从设置里读。
		if err := s.clip.SetLimit(settings.FixedClipboardLimit); err != nil {
			return fmt.Errorf("%w: %w", ErrClipboardLimitFailed, err)
		}
	}
	return nil
}

// ListDevices 列出设备：发现层看到的（在线/离线），加上已配对但当前没被
// 发现到的（标成离线）。同一 ID 只出一条。
func (s *LanlinkService) ListDevices() []Device {
	out := make([]Device, 0)
	if s == nil {
		return out
	}
	seen := make(map[string]bool)
	if s.disc != nil {
		// 立刻发起一轮主动查询（Discovery.Probe 自带 2 秒节流），不等下一个 mDNS 周期。
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			s.disc.Probe(ctx)
		}()
		for _, p := range s.disc.List() {
			seen[p.ID] = true
			online := p.Online
			if !online && s.live != nil && s.live(p.ID) {
				// mDNS 条目还在但已判离线，而直连探测（TTL 内）通过：按在线报。
				online = true
			}
			out = append(out, Device{
				ID:       p.ID,
				Name:     p.Name,
				Addr:     discoveryAddr(p),
				Online:   online,
				Paired:   s.peers != nil && s.peers.IsPaired(p.ID),
				LastSeen: p.LastSeen,
			})
		}
	}
	if s.peers != nil {
		for _, p := range s.peers.List() {
			if seen[p.ID] {
				continue
			}
			out = append(out, Device{
				ID:     p.ID,
				Name:   p.Name,
				Addr:   p.Addr,
				Online: s.live != nil && s.live(p.ID),
				Paired: true,
			})
		}
	}
	// 在线的排前面，其次按名字、ID 稳定排序。
	sort.Slice(out, func(i, j int) bool {
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// discoveryAddr 发现层的地址拼成 host:port；端口未知时只给地址。
func discoveryAddr(p discovery.Peer) string {
	if p.Addr == "" {
		return ""
	}
	if p.Port <= 0 {
		return p.Addr
	}
	return net.JoinHostPort(p.Addr, strconv.Itoa(p.Port))
}

// ListClipboard 列出剪贴板历史（最新在前，返回拷贝）。
func (s *LanlinkService) ListClipboard() []clipboard.Entry {
	if s == nil || s.clip == nil {
		return []clipboard.Entry{}
	}
	return s.clip.List()
}

// RemoveClipboard 本机删除一条。删不掉（不存在）返回 err.clipboard.notFound。
// 删完只广播一条删除通知，对端按规则会忽略（删除只有本机可做）。
func (s *LanlinkService) RemoveClipboard(id string) error {
	if s == nil || s.clip == nil {
		return ErrUnavailable
	}
	id = strings.TrimSpace(id)
	ok, err := s.clip.Delete(id)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrClipboardDeleteFailed, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrClipboardNotFound, id)
	}
	if s.syncer != nil {
		s.syncer.PublishDelete(context.Background(), id)
	}
	return nil
}

// ClearClipboard 本机清空未锁定的条目（锁定条目保留，既有语义不变）。
func (s *LanlinkService) ClearClipboard() error {
	if s == nil || s.clip == nil {
		return ErrUnavailable
	}
	if _, err := s.clip.Clear(); err != nil {
		return fmt.Errorf("%w: %w", ErrClipboardClearFailed, err)
	}
	return nil
}

// SetClipboardLocked 本机锁定 / 解锁一条，并把状态变化广播给已配对设备。
func (s *LanlinkService) SetClipboardLocked(id string, locked bool) error {
	if s == nil || s.clip == nil {
		return ErrUnavailable
	}
	id = strings.TrimSpace(id)
	if err := s.clip.SetLocked(id, locked); err != nil {
		return fmt.Errorf("%w: %w", ErrClipboardLockFailed, err)
	}
	if s.syncer != nil {
		s.syncer.PublishLock(context.Background(), id, locked)
	}
	return nil
}

// SendFile 把一个或多个本地文件发给已配对设备 deviceID。
//
// 返回的 transferID 是这次发送的传输 id（多个文件用逗号连接）。整个发送
// 同步执行：拿到返回值时已经发完或已经失败。未配对返回 err.pair.notPaired；
// 对方操作权限为禁止时原样带回 err.transfer.permissionDenied。
func (s *LanlinkService) SendFile(deviceID string, paths []string) (string, error) {
	if s == nil || s.sender == nil || s.peers == nil {
		return "", ErrUnavailable
	}
	id := strings.TrimSpace(deviceID)
	peer, ok := s.peers.Get(id)
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrDeviceNotPaired, id)
	}
	if len(paths) == 0 {
		return "", fmt.Errorf("%w：没有选择文件", ErrSendFailed)
	}
	ids := make([]string, 0, len(paths))
	for _, p := range paths {
		tid, err := s.sender.SendFile(context.Background(), peer, p)
		if err != nil {
			// 原因原样带回：对端明确拒绝时错误里带错误码与文案。
			return "", err
		}
		ids = append(ids, tid)
	}
	return strings.Join(ids, ","), nil
}
