package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/klphp/lanlink/internal/ai"
	"github.com/klphp/lanlink/internal/api"
	"github.com/klphp/lanlink/internal/autostart"
	"github.com/klphp/lanlink/internal/clipboard"
	"github.com/klphp/lanlink/internal/config"
	"github.com/klphp/lanlink/internal/discovery"
	"github.com/klphp/lanlink/internal/input"
	"github.com/klphp/lanlink/internal/mcp"
	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/platform"
	"github.com/klphp/lanlink/internal/remote"
	"github.com/klphp/lanlink/internal/screenshot"
	"github.com/klphp/lanlink/internal/server"
	"github.com/klphp/lanlink/internal/services"
	"github.com/klphp/lanlink/internal/settings"
	"github.com/klphp/lanlink/internal/shared"
	"github.com/klphp/lanlink/internal/transfer"
	"github.com/klphp/lanlink/internal/tray"
	"github.com/klphp/lanlink/internal/uiapi"
	"github.com/klphp/lanlink/internal/update"
	"github.com/klphp/lanlink/internal/window"
)

// controlWindowName 受控端「停止控制」浮窗的窗口名（config/windows.yaml 同名段）。
const controlWindowName = "control-stop"

func main() {
	// 升级功能的自检与演练开关。升级必须能"不开窗口、不点界面"验证，
	// 否则每轮验证都要人守着点，永远做不到流程化。
	//   --check-update    查到什么版本、会挑哪个包、校验和对不对
	//   --install-update  真的走一遍下载→校验→替换/打开→重启
	if hasArg(os.Args[1:], "--check-update") {
		os.Exit(runUpdateProbe())
	}
	if hasArg(os.Args[1:], "--install-update") {
		os.Exit(runUpdateInstall())
	}
	// `lanlink mcp:stdio`：用 stdio 传输跑 MCP server（stdout 是协议通道，
	// 日志走 stderr/文件）。不启动 GUI，配置/包装完直接退出。
	if hasArg(os.Args[1:], "mcp:stdio") {
		os.Exit(runMCPStdio())
	}

	if err := bootOSGuard(); err != nil {
		return
	}

	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	// ── 本机设置（JSON 存储）──
	// 读写全部走 settings.Store：内部加锁、原子写、文件损坏时保留原样。
	// 这里只构造一次并打一行落盘路径，读取一次确认文件能不能用；
	// 界面与网络侧的接入留给后续轮次。
	settingsStore, err := settings.New("")
	if err != nil {
		slog.Error("本机设置不可用，本次以默认值运行", "err", err)
	} else {
		slog.Info("本机设置", "path", settingsStore.Path())
		if _, err := settingsStore.Get(); err != nil {
			// 文件坏了不覆盖用户文件：读不到就带原因告警，用上一次可用值跑。
			slog.Warn("本机设置读取失败，沿用上一次可用值（文件保持原样）", "err", err)
		}
	}

	// ── 局域网发现（mDNS）──
	//
	// 只回答「同一局域网里现在有谁」：周期查询对方的 id/name/ver 并维护
	// 设备表，对等关系，没有主机。本轮服务端口还没定（真实监听见下一轮），
	// 所以暂时不对外广播，只做发现侧；设备 ID 首次启动生成后落盘复用。
	discTransport := discovery.MDNSTransport(slog.Default())
	// 下面几层是在嵌套分支里构造的（任何一层失败都不影响其余功能），
	// 这里先把建好的实例记下来，application.New 时一次性交给前端服务门面。
	svcUI := uiapi.New(uiapi.Options{Logger: slog.Default()})
	var (
		svcDisc   *discovery.Discovery
		svcClip   *clipboard.Store
		svcSyncer *clipboard.Syncer
		svcPeers  *pair.Peers
		svcSender *transfer.Sender
		// 已配对设备的主动存活兜底（mDNS 收不到应答时判定在线，带 TTL）。
		svcLive *pair.Liveness
		// 配对（一次性文本码）：本机身份、配对服务端、回退显示名。
		svcIdent      *pair.Identity
		svcPairing    *pair.Pairing
		svcFallbackNm string
		// 可信通道 / 配对服务的实际监听端口（首选端口被占时回退过，与默认不同）。
		svcTrustPort int
		svcPairPort  int
		// 跨机截屏：本机截屏服务 + 发起方客户端（可信通道 screen.*）。
		svcShot      *screenshot.Service
		svcRemoteCli *remote.Client
		// 跨机键鼠注入发起方（走可信通道 input.event）。
		svcInputCli *input.Client
		// 本机共享目录表（唯一写入方，shared.json）。
		svcSharedStore *shared.Store
		// 远程改到 mcpEnabled 时应用开关：lanlinkSvc 在后面才构造，先挂闭包变量。
		applyMcpEnabled func(bool)
		// notifyPeerSettingsChanged 对端发来 settings.changed：本地事件提示重拉。
		notifyPeerSettingsChanged func(deviceID string)
		// 受控态机（本机收到远程 input.event 时开浮窗、暂停注入）。
		svcInputControl *input.Control
		// controlWM 窗口管理器（application.New 之后才建），浮窗开关回调经它。
		controlWM atomic.Pointer[window.Manager]
		// trayHooks 托盘建好后才赋值（截屏期间切「正在被截屏」图标 / 刷新菜单）。
		traySetState  func(tray.State) error
		trayRefreshFn func()
	)
	// ── 受控态机（受控端「停止控制」浮窗）──
	//
	// 无条件构造（配对通道没起来也要有）：绑定方法 InputControlState 永远可用。
	// 开关浮窗的回调走 controlWM（窗口管理器在 application.New 之后才建），
	// 此刻还是空指针，所以用原子指针晚绑定；wm 为 nil 时只是不显示浮窗。
	// 浮窗名 control-stop（config/windows.yaml）；关掉后 manager 会从打开表
	// 删除，下次 Open 重建，不用这里缓存。
	svcInputControl = input.NewControl(slog.Default(), func(active bool) {
		wm := controlWM.Load()
		if wm == nil {
			return
		}
		if active {
			if err := wm.Open(controlWindowName); err != nil {
				slog.Warn("打开受控浮窗失败", "window", controlWindowName, "err", err)
			}
			return
		}
		if err := wm.Close(controlWindowName); err != nil {
			// 浮窗本来就没开着（用户点停止时 Stop 里已关过）：正常路径，不刷 warn。
			slog.Debug("受控浮窗已关闭或未打开", "window", controlWindowName, "err", err)
		}
	})

	// ── 共享目录表（本机读写，唯一写入方）──
	//
	// 构造放在配对通道之外：配对端口被占只会让「配对」相关能力降级，
	// 不能让共享目录表跟着变 nil —— 那样 ListSharedDirs 会回 err.shared.unavailable。
	// 目录表存 os.UserConfigDir()/lanlink/shared.json（0600、原子写），
	// 每台只在本机增删自己要共享的目录，权限 ro / rw / modify 由本机设定。
	// 远端请求按本机「操作权限」自动应答：禁止时回带设备名的拒绝原因。
	if sharedStore, shErr := shared.New(""); shErr != nil {
		slog.Warn("共享目录表不可用（文件保持原样，不覆盖）", "err", shErr)
	} else {
		svcSharedStore = sharedStore
		slog.Info("共享目录已就绪", "path", sharedStore.Path())
		// 首次启动（shared.json 文件不存在）自动开一份默认共享目录
		// （家目录下 LanLink，权限可改），免去用户手工添加；文件已存在一律不动，
		// 用户删掉的目录不会被自动加回来。失败只记日志，不挡启动。
		if seedErr := sharedStore.EnsureDefault(); seedErr != nil {
			slog.Warn("默认共享目录未能自动创建，可在设置页手工添加", "err", seedErr)
		} else {
			slog.Info("默认共享目录已就绪", "path", shared.DefaultSharePath)
		}
	}

	if deviceID, err := discovery.LoadOrCreateDeviceID(""); err != nil {
		slog.Warn("设备 ID 不可用，局域网发现未启动（其余功能不受影响）", "err", err)
	} else {
		// 设备名优先用本机设置里的 deviceName，留空时退回主机名。
		devName := ""
		if settingsStore != nil {
			if s, err := settingsStore.Get(); err == nil {
				devName = strings.TrimSpace(s.DeviceName)
			}
		}
		if devName == "" {
			if h, err := os.Hostname(); err == nil {
				devName = h
			} else {
				devName = "lanlink"
			}
		}

		// 广播只当线索：进设备表前必须过 identify 身份校验（id / 协议版本 / 实际端口）。
		// verifier 在身份加载完成后赋值，之前（还没开始 Run）一律不放行。
		var verifier *pair.Verifier
		disc := discovery.New(discTransport, discovery.Options{
			OwnID: deviceID,
			Verify: func(id, addr string, port, pairPort int) bool {
				if verifier == nil {
					// 配对通道没起来（身份缺失/端口占用）：保持旧行为，不额外拦发现。
					return true
				}
				return verifier.Allow(id, addr, port, pairPort)
			},
		})
		svcDisc = disc
		slog.Info("局域网发现已启动", "deviceId", deviceID, "service", discovery.ServiceName, "name", devName)
		discCtx, discCancel := context.WithCancel(context.Background())
		defer discCancel()

		// ── 配对通道（自签 TLS，只认配对记录里的公钥）──
		//
		// 身份与设备 ID 同一套落盘：device-id 复用发现层的那个文件，
		// identity.json 存 Ed25519 密钥对（目录 0700、文件 0600），
		// 配对记录在 peers.json。文件损坏时报错并保留原文件，通道不启动。
		ident, ierr := pair.LoadOrCreateIdentity("")
		var (
			pstore *pair.Peers
			perr   error
		)
		if ierr == nil {
			pstore, perr = pair.OpenPeers("")
		}
		if ierr != nil {
			slog.Warn("本机身份不可用，配对通道未启动（发现与其余功能不受影响）", "err", ierr)
		} else if perr != nil {
			// 配对记录损坏时不覆盖原文件；通道不启动，免得带着空表跑
			// 被当成「谁都没配对」。
			slog.Warn("配对记录不可用，配对通道未启动（文件保持原样）", "err", perr)
		} else if pserver, serr := pair.NewServer(ident, pstore, pair.ServerOptions{Name: devName}); serr != nil {
			slog.Warn("配对通道创建失败", "err", serr)
		} else if serr := pserver.Start(); serr != nil {
			slog.Warn("配对通道启动失败（端口可能被占用）", "err", serr)
		} else {
			defer pserver.Close()
			// 身份校验器：发现条目的身份核对 + 出站连接按已校验发现列表解析实际端口。
			verifier = pair.NewVerifier(ident, pstore, slog.Default())
			pair.SetDiscoveryResolver(verifier.Lookup)
			svcPeers = pstore
			svcIdent = ident
			// 主动存活兜底：mDNS 收不到应答时（Windows 实测），已配对设备
			// 靠 peers.json 里记的地址 + 配对端口直连 identify 判定可达（带 TTL）。
			svcLive = pair.NewLiveness(ident, pstore, pair.LivenessOptions{
				Log:        slog.Default(),
				PairPortOf: verifier.PairPort,
				// 发现层已经判它在线就不用再探（探测只补「发现表里没有 / 已离线」的洞）。
				SkipProbe: func(id string) bool {
					p, ok := disc.Get(id)
					return ok && p.Online
				},
				OpPerm: func() string {
					if settingsStore != nil {
						if cur, gerr := settingsStore.Get(); gerr == nil {
							return cur.OpPermission
						}
					}
					return settings.Default().OpPermission
				},
			})
			go svcLive.Run(discCtx)
			svcFallbackNm = devName
			svcTrustPort = pserver.Port()
			// 配对服务端（一次性文本码）：独立端口，起不来只影响配对码，
			// 可信通道与其余功能照旧。
			if pr := pair.NewPairing(ident, pstore, pair.PairingOptions{
				Name: devName, TrustPort: pserver.Port(),
				OpPerm: func() string {
					if settingsStore != nil {
						if cur, gerr := settingsStore.Get(); gerr == nil {
							return cur.OpPermission
						}
					}
					return settings.Default().OpPermission
				},
			}); pr != nil {
				if err := pr.Start(); err != nil {
					slog.Warn("配对端口启动失败（自动信任不可用，其余不受影响）", "err", err)
				} else {
					defer pr.Close()
					svcPairing = pr
					svcPairPort = pr.Port()
					slog.Info("配对服务已启动", "port", pr.Port())

					// ── 自动信任（TOFU）：发现到设备就自动握手，不再需要配对码 ──
					//
					// 订阅发现表，看到一台还没信任的设备就用它的配对端口发起一次
					// trust 握手，双方各自写 peers.json。自己（同 ID）跳过，已信任跳过，
					// 同一设备 15 秒内只试一次，并发上限 8 —— 100 台设备也不会一下开一堆连接。
					autoTrust := pair.NewAutoTrust(ident, pstore, pair.AutoTrustOptions{
						Name: devName, TrustPort: pserver.Port(), PairPort: svcPairPort, Logger: slog.Default(),
					})
					consider := func(peers []discovery.Peer) {
						for _, p := range peers {
							if !p.Online || p.Addr == "" {
								continue
							}
							autoTrust.Consider(discCtx, p.ID, p.Name, p.Addr, p.PairPort)
						}
					}
					cancelSub := disc.Subscribe(consider)
					defer cancelSub()
					go consider(disc.List())
					// 定时重扫设备表：发现表没变化时不会再有回调，第一次握手失败
					// （比如对方那一刻还没起好配对端口、或还在跑旧版本）之后就一直
					// 不会重试。每 20 秒补扫一次，Consider 自己按 15 秒节流。
					go func() {
						t := time.NewTicker(20 * time.Second)
						defer t.Stop()
						for {
							select {
							case <-discCtx.Done():
								return
							case <-t.C:
								consider(disc.List())
							}
						}
					}()
				}
			}

			// ── 剪贴板历史（后端层，本轮不接界面）──
			//
			// 历史存 os.UserConfigDir()/lanlink/clipboard.json（0600、原子写），
			// 上限固定 99（settings.FixedClipboardLimit，不读设置）。已配对设备之间走上面
			// 这条可信通道推送新增/锁定变化；「操作权限 = 禁止」时拒收远端请求。
			clipLimit := settings.FixedClipboardLimit
			if clipStore, cerr := clipboard.New("", clipLimit); cerr != nil {
				slog.Warn("剪贴板历史不可用（文件保持原样，不覆盖）", "err", cerr)
			} else {
				slog.Info("剪贴板历史", "path", clipStore.Path(), "limit", clipStore.Limit())
				svcClip = clipStore
				syncer := clipboard.NewSyncer(clipStore, ident, pstore, slog.Default())
				svcSyncer = syncer
				if settingsStore != nil {
					clipStore.SetOpPermission(func() string {
						if cur, gerr := settingsStore.Get(); gerr == nil {
							return cur.OpPermission
						}
						return settings.Default().OpPermission
					})
				}
				syncer.Register(pserver)
				// 定期按 hash 对账：补齐离线 / 推送失败期间漏掉的条目（幂等去重）。
				go syncer.Run(discCtx)
				// 本机剪贴板监听：系统剪贴板不可用时只做历史存储，不影响其余功能。
				w := clipboard.NewWatcher(clipStore, syncer, clipboard.SystemSource{}, slog.Default())
				w.SetSelfName(func() string { return devName })
				go w.Run(discCtx)
			}

			// ── 发送文件（接收端，本轮不接界面）──
			//
			// 落盘目录取本机设置的 receiveDir（默认 ~/Downloads/LanLink，展开成
			// 绝对路径），目录不存在时由接收端按 0700 创建。操作权限读取函数与
			// 剪贴板同步共用同一个设置来源：禁止时回绝并带原因。
			rcv := transfer.NewReceiver(transfer.ReceiverOptions{
				Dir: func() string {
					dir := settings.Default().ReceiveDir
					if settingsStore != nil {
						if cur, gerr := settingsStore.Get(); gerr == nil && strings.TrimSpace(cur.ReceiveDir) != "" {
							dir = cur.ReceiveDir
						}
					}
					p, eerr := transfer.ExpandHome(dir)
					if eerr != nil {
						slog.Warn("接收目录不可用", "dir", dir, "err", eerr)
						return ""
					}
					return p
				},
				OpPerm: func() string {
					if settingsStore != nil {
						if cur, gerr := settingsStore.Get(); gerr == nil {
							return cur.OpPermission
						}
					}
					return settings.Default().OpPermission
				},
				Logger: slog.Default(),
			})
			rcv.Register(pserver)
			// 发送端（界面「发送文件」走它）：与接收端同一对身份与配对表。
			svcSender = transfer.NewSender(ident, pstore, transfer.SenderOptions{
				Logger: slog.Default(),
			})
			slog.Info("发送文件接收端已就绪", "op", transfer.OpSend)

			// 共享目录表已在配对分支之外无条件构造（svcSharedStore）；
			// 这里只把它接到可信通道上，配对通道没起来时本机读写照常可用。
			if svcSharedStore != nil {
				shared.NewService(svcSharedStore, shared.ServiceOptions{
					OpPerm: func() string {
						if settingsStore != nil {
							if cur, gerr := settingsStore.Get(); gerr == nil {
								return cur.OpPermission
							}
						}
						return settings.Default().OpPermission
					},
					ConfigMode: func() string {
						if settingsStore != nil {
							if cur, gerr := settingsStore.Get(); gerr == nil {
								return cur.ConfigMode
							}
						}
						return settings.Default().ConfigMode
					},
					Name:   func() string { return devName },
					Logger: slog.Default(),
				}).Register(pserver)
			}

			// ── 跨机截屏（可信通道 screen.displays / screen.capture）──
			//
			// 被截方不弹确认框：按本机「操作权限」自动应答（禁止 → 带原因的拒绝）。
			// 截屏期间回调把托盘图标切到「正在被截屏」，结束恢复。
			shotSvc := screenshot.New(screenshot.Options{Settings: settingsStore, Logger: slog.Default()})
			svcShot = shotSvc
			svcRemoteCli = remote.NewClient(ident, settingsStore, slog.Default())
			rsrv := remote.NewServer(remote.ServerOptions{
				Service: shotSvc,
				Name:    func() string { return devName },
				OpPerm: func() string {
					if settingsStore != nil {
						if cur, gerr := settingsStore.Get(); gerr == nil {
							return cur.OpPermission
						}
					}
					return settings.Default().OpPermission
				},
				OnCaptureState: func(active bool) {
					if traySetState == nil {
						return
					}
					if active {
						if err := traySetState(tray.StateCaptured); err != nil {
							slog.Warn("托盘切到正在被截屏失败", "err", err)
						}
						return
					}
					if err := traySetState(tray.StateIdle); err != nil {
						slog.Warn("托盘恢复状态失败", "err", err)
					}
				},
				Logger: slog.Default(),
			})
			rsrv.Register(pserver)
			slog.Info("跨机截屏已就绪", "ops", remote.OpDisplays+","+remote.OpCapture)

			// ── 远程设置（可信通道 settings.get / settings.set）──
			//
			// 被改的那台自己把关（两道门都在本机判）：操作权限 = 禁止回
			// err.settings.remoteDenied；配置修改权限 != 跟随回 err.settings.notFollow。
			// 远程只能改白名单里的常规字段，配置修改权限 / 操作权限一律回绝。
			settingsRemote := settings.NewRemoteService(settingsStore, settings.RemoteServiceOptions{
				OpPerm: func() string {
					if settingsStore != nil {
						if cur, gerr := settingsStore.Get(); gerr == nil {
							return cur.OpPermission
						}
					}
					return settings.Default().OpPermission
				},
				OnApplied: func(next settings.Settings) {
					if svcClip != nil {
						if lerr := svcClip.SetLimit(settings.FixedClipboardLimit); lerr != nil {
							slog.Warn("远程改设置后重置剪贴板条数上限失败", "err", lerr)
						}
					}
					// mcpEnabled 改了立即生效（SetMcpEnabled 会再把值写回设置，幂等）。
					if applyMcpEnabled != nil {
						applyMcpEnabled(next.McpEnabled)
					}
					// 托盘重画与窗口通知由 settingsStore 的写入回调统一负责
					// （handleSet 走的 Patch 已经触发过一次），这里不再重复触发。
				},
				// 对端改完自己的设置发来 settings.changed：只提示窗口重拉那台设备，
				// 不照搬任何传来的字段。
				OnPeerChanged: func(deviceID string) {
					if notifyPeerSettingsChanged != nil {
						notifyPeerSettingsChanged(deviceID)
					}
				},
				KnownPeer: func(id string) bool {
					if svcPeers == nil {
						return false
					}
					_, ok := svcPeers.Get(id)
					return ok
				},
				Logger: slog.Default(),
			})
			settingsRemote.Register(pserver)
			slog.Info("远程设置已就绪", "ops", settings.OpGet+","+settings.OpSet)

			// ── 跨机键鼠注入（可信通道 input.event）──
			//
			// 被注入方不弹确认框：按本机「操作权限」自动应答（禁止 → 带原因的拒绝）；
			// 本机没有辅助功能授权时回 err.input.permissionDenied 加指引。
			inputSvc := input.New(input.Options{Logger: slog.Default(), Control: svcInputControl})
			inSrv := input.NewServer(input.ServerOptions{
				Service: inputSvc,
				Name:    func() string { return devName },
				OpPerm: func() string {
					if settingsStore != nil {
						if cur, gerr := settingsStore.Get(); gerr == nil {
							return cur.OpPermission
						}
					}
					return settings.Default().OpPermission
				},
				Logger: slog.Default(),
			})
			inSrv.Register(pserver)
			svcInputCli = input.NewClient(ident, slog.Default())
			if ok, perr := inputSvc.Permission(); perr == nil && !ok {
				slog.Warn("本机尚未获得辅助功能授权，远程键鼠注入会返回 err.input.permissionDenied", "hint", input.PermissionHint)
			}
			slog.Info("跨机键鼠注入已就绪", "op", input.OpEvent)

			// ── MCP 被请求方（mcp.exec / mcp.fsstat / mcp.fsread / mcp.fsgrep / mcp.logread）──
			//
			// 按本机「操作权限」自动应答，不弹确认框：禁止时回
			// err.mcp.permissionDenied 并写明是本机拒绝的。
			mcpRemote := &mcp.RemoteServer{
				Local: mcpLocal(settingsStore),
				Name:  func() string { return devName },
				OpPerm: func() string {
					if settingsStore != nil {
						if cur, gerr := settingsStore.Get(); gerr == nil {
							return cur.OpPermission
						}
					}
					return settings.Default().OpPermission
				},
				Log: slog.Default(),
			}
			// 第四批：界面结构（window.list / ui.tree / ui.find）复用 mcp.RemoteServer 的 UI 服务。
			mcpRemote.UI = svcUI
			mcpRemote.Register(pserver)
			slog.Info("MCP 远程操作已就绪", "ops", "mcp.exec,mcp.fsstat,mcp.fsread,mcp.fsgrep,mcp.logread,mcp.fstail,mcp.fsget,mcp.fsput,mcp.execbg,mcp.jobstatus,mcp.joblog,mcp.jobkill,mcp.windows,mcp.uitree,mcp.uifind")

			// 发现层广播真实监听端口（TXT 仍带 id/name/ver）。
			stopAdv, aerr := disc.Advertise(discovery.Advertisement{
				ID: deviceID, Name: devName, Port: pserver.Port(), PairPort: svcPairPort,
			})
			if aerr != nil {
				slog.Warn("mDNS 广播失败，对方会发现不到这台设备", "err", aerr)
			} else {
				defer stopAdv()
			}
			slog.Info("配对通道已启动", "port", pserver.Port(), "peers", len(pstore.List()))
		}

		go disc.Run(discCtx)
	}

	// ── MCP 工具层（第一批 6 个：node.list / exec / fs.stat / fs.read / fs.grep / log.read）──
	//
	// 回环 HTTP 只绑 127.0.0.1（工具能执行命令，绝不能暴露到局域网）；
	// stdio 走 `lanlink mcp:stdio` 子命令。起不来只告警，不影响其余功能。
	mcpSvc := &mcp.Service{
		Local: mcpLocal(settingsStore),
		Peers: svcPeers,
		Ident: svcIdent,
		Log:   slog.Default(),
		// 第三批工具复用已有后端：截屏（本机 + 跨机）、发文件。
		Shot:       svcShot,
		ShotRemote: svcRemoteCli,
		Sender:     svcSender,
		// 第四批工具：界面结构（window.list / ui.tree / ui.find）。
		UI: svcUI,
	}
	if svcDisc != nil {
		mcpSvc.Lookup = func(id string) (string, bool) {
			if p, ok := svcDisc.Get(id); ok {
				return p.Addr, p.Online
			}
			return "", false
		}
	}
	if svcLive != nil {
		mcpSvc.Probe = svcLive.Alive
	}
	// MCP 回环入口改成按开关启停：界面能关掉它，关掉时不监听。
	// 这里只给出启停实现，真正启动在下面 SetMcpEnabled(true) 处（初始值看设置）。
	var mcpHTTPRef atomic.Pointer[mcp.HTTPServer]
	var mcpMu sync.Mutex
	startMCP := func() (string, error) {
		mcpMu.Lock()
		defer mcpMu.Unlock()
		if h := mcpHTTPRef.Load(); h != nil {
			return h.Addr(), nil
		}
		h, herr := mcp.StartHTTP(context.Background(), mcpSvc, mcp.LoopbackAddr, slog.Default())
		if herr != nil {
			return "", herr
		}
		mcpHTTPRef.Store(h)
		slog.Info("MCP HTTP 入口已就绪", "addr", h.Addr(), "tools", len(mcp.ToolNames))
		return h.Addr(), nil
	}
	stopMCP := func() error {
		mcpMu.Lock()
		defer mcpMu.Unlock()
		h := mcpHTTPRef.Swap(nil)
		if h == nil {
			return nil
		}
		return h.Close()
	}
	clientsMCP := func() int {
		if h := mcpHTTPRef.Load(); h != nil {
			return h.Clients()
		}
		return 0
	}
	defer func() { _ = stopMCP() }()

	// ── 内嵌本地 HTTP 服务 ──
	// 先启动再开窗口：窗口里的前端可能需要立刻访问本地接口，
	// 顺序反了会有一段时间接口还没起来。
	srv := server.New(cfg.Server)
	if err := srv.Start(); err != nil {
		// 本地服务起不来不该让整个应用挂掉 —— bindings 仍然可用，
		// 只是外部调用和 HTTP 接口没了。降级并明确告警。
		slog.Error("本地服务启动失败，HTTP 接口不可用（bindings 不受影响）", "err", err)
	} else if srv.Addr() != "" {
		slog.Info("本地接口就绪", "url", srv.URL())
	}

	// 关掉禁止多开、又给内嵌服务写死了端口：多开时第二个实例会监听失败。
	// 只在真的启用了内嵌服务时才需要关心，没用 server 的应用可以无视。
	warnFixedPort(cfg)

	// ── 外部 API 客户端 ──
	apiMgr := api.NewManager(cfg, cfg.APIs)

	// 自更新服务的壳。它需要在 Services 列表里，但真正的 Manager 依赖
	// app 实例（application.New 之后才有），所以这里先建壳、后绑定 ——
	// 和窗口管理器同一套做法。
	updateSvc := &services.UpdateService{}

	// 界面门面：直接拿 main 里已经构造好的四层实例（不另开第二份 Store）。
	lanlinkSvc := services.NewLanlinkService(settingsStore, svcDisc, svcClip, svcSyncer, svcSender, svcPeers)
	// 对端改完设置发 settings.changed 过来：只发本地事件提示面板重拉那台设备。
	notifyPeerSettingsChanged = lanlinkSvc.EmitRemoteSettingsChanged
	// 远程改了 mcpEnabled 后立即启停 MCP 入口（开关已生效，写回由 SetMcpEnabled 负责）。
	applyMcpEnabled = func(on bool) {
		if lanlinkSvc.McpStatus().Enabled == on {
			return
		}
		if merr := lanlinkSvc.SetMcpEnabled(on); merr != nil {
			slog.Warn("远程改设置后应用 MCP 开关失败", "mcpEnabled", on, "err", merr)
		}
	}
	lanlinkSvc.AttachPairing(svcIdent, svcPairing, svcFallbackNm)
	if svcLive != nil {
		lanlinkSvc.AttachLiveness(svcLive.Alive)
	}
	lanlinkSvc.SetTrustPort(svcTrustPort)
	lanlinkSvc.AttachScreenshot(svcShot, svcRemoteCli)
	lanlinkSvc.AttachInput(svcInputCli)
	lanlinkSvc.AttachShared(svcSharedStore)
	// MCP 回环入口的启停与状态（界面通过 McpStatus / SetMcpEnabled 看与改）。
	lanlinkSvc.AttachMCP(startMCP, stopMCP, clientsMCP)
	// 开机自启动：设置里 autoStart 变了才动系统注册（macOS LaunchAgent / Windows Run 键）。
	lanlinkSvc.AttachAutoStart(func(enabled bool) error {
		if enabled {
			return autostart.Enable()
		}
		return autostart.Disable()
	})
	// 初始状态读设置里的 mcpEnabled（默认开；回环且只绑 127.0.0.1）。
	// 读不到设置（文件损坏）时按默认值开，别因此把 MCP 也弄没了。
	mcpOn := settings.Default().McpEnabled
	if cur, gerr := settingsStore.Get(); gerr == nil {
		mcpOn = cur.McpEnabled
	} else {
		slog.Warn("读设置失败，MCP 开关按默认值处理", "err", gerr)
	}
	if err := lanlinkSvc.SetMcpEnabled(mcpOn); err != nil {
		slog.Warn("MCP 回环入口未启动（不影响其余功能）", "err", err)
	}

	// ── AI ──
	//
	// 用户设置（密钥、选中的服务商）落在用户配置目录，不进 config/app.yaml：
	// 那份配置会被打包进二进制、也会进 git。
	aiMgr := ai.NewManager(cfg.AI, cfg.AIKey, userDataDir())
	aiSvc := &services.AIService{}
	if cfg.AI.IsEnabled() {
		if err := cfg.AI.Validate(); err != nil {
			// 配错了只告警：AI 坏掉不该让整个应用起不来
			slog.Warn("AI 配置有问题，AI 功能可能不可用", "err", err)
		}
		slog.Info("AI 已启用",
			"default", aiMgr.Default(),
			"providers", len(cfg.AI.Providers),
			"localProbe", cfg.AI.Local.Enabled)
	} else {
		slog.Info("AI 未启用（config/app.yaml 的 ai.enabled）")
	}

	// ── Wails 应用 ──
	//
	// wmRef 用来在「第二个实例被启动」的回调里激活主窗口。
	// 回调可能早于窗口管理器创建就触发（第二个实例启动得很快），
	// 所以用原子指针 + 轮询兜底，而不是直接闭包捕获 —— 捕获到 nil 就永久失效。
	var wmRef atomic.Pointer[window.Manager]

	// AppService：除应用信息外还持有「界面语言」状态（locale.json）。语言变了要
	// 立刻按新语言重建托盘菜单 —— 走现成的 trayRefreshFn，不开常驻 goroutine。
	appSvc := &services.AppService{Config: cfg, Server: srv}
	appSvc.OnLocaleChange = func(locale string, labels map[string]string) {
		// 先把内置兜底底稿换成新语言（labels 缺键或为空时不至于退回中文），
		// 再用前端推来的译文覆盖。
		tray.SetLocaleBase(locale)
		if len(labels) > 0 {
			tray.SetLabels(labels)
		}
		if trayRefreshFn != nil {
			trayRefreshFn()
		}
	}

	opts := application.Options{
		Name:        cfg.App.Name,
		Description: cfg.App.Identifier,
		Services: []application.Service{
			// 依赖通过构造注入，而不是让服务内部去 Get() 全局单例 ——
			// 全局单例看着省事，但单测没法替换，多实例也没法隔离
			application.NewService(&services.WindowService{}), // 当前窗口控制
			application.NewService(&window.ServiceProvider{}), // 多窗口管理
			application.NewService(appSvc),
			application.NewService(updateSvc),                                        // 自更新（下面后置绑定 Manager）
			application.NewService(aiSvc),                                            // AI（下面后置绑定 Manager 与 app）
			application.NewService(lanlinkSvc),                                       // Lanlink 领域（设置/设备/剪贴板/发送文件）
			application.NewService(services.NewInputControlService(svcInputControl)), // 受控浮窗（停止控制）
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		// 托盘常驻：关掉最后一个窗口不退出进程 —— 真退出走托盘「退出 LanLink」
		// 或 macOS 的 Cmd+Q。设成 true 的话关掉设置窗口进程就没了。
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
			// Accessory：不进 Dock、不出菜单栏应用菜单，只在菜单栏留托盘图标。
			ActivationPolicy: application.ActivationPolicyAccessory,
		},
		// Windows/Linux 同样要「关最后一个窗口不退出」：默认行为是 PostQuitMessage
		// 直接退进程，托盘常驻失效。
		Windows: application.WindowsOptions{
			DisableQuitOnLastWindowClosed: true,
		},
		Linux: application.LinuxOptions{
			DisableQuitOnLastWindowClosed: true,
		},
	}

	// ── 禁止多开（单实例）──
	//
	// 由 config/app.yaml 的 app.singleInstance 控制，默认 true。
	// 关掉之后第二个实例会真的起来，这时内嵌服务就必须用「系统分配端口」
	// 否则监听失败 —— 见下面的 warnFixedPort。
	if cfg.App.SingleInstanceOrDefault() {
		if runtime.GOOS == "windows" {
			// Windows 上不用 Wails v3.1.0 自带的单实例锁：它建了命名互斥量却把
			// handle 丢掉，重复创建又不报错，第二个实例不会走「已运行」分支，
			// 两个进程并存互抢配对端口 47531。这里自己用 CreateMutexEx 判活。
			release, already := acquireSingleInstance(instanceID(cfg))
			if already {
				slog.Info("已有实例在运行，本实例退出", "instance", instanceID(cfg))
				return
			}
			defer release()
		} else {
			opts.SingleInstance = &application.SingleInstanceOptions{
				UniqueID: instanceID(cfg),
				OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
					// 第二个实例已经把参数递过来并自行退出了，这里只负责把第一实例
					// 的窗口拉到前面。不写这段的话，用户双击图标毫无反应，会以为程序坏了。
					slog.Info("检测到第二个实例，激活主窗口", "args", data.Args, "workdir", data.WorkingDir)
					activate := func() bool {
						m := wmRef.Load()
						if m == nil {
							return false // 还在启动中，交给轮询
						}
						if name, ok := cfg.MainWindowName(); ok {
							// Open 对已存在的窗口是 Focus + Restore，不会重复创建
							if err := m.Open(name); err != nil {
								slog.Warn("激活主窗口失败", "name", name, "err", err)
							}
						}
						return true
					}
					if !activate() {
						go func() {
							for i := 0; i < 30; i++ { // 最多等 3 秒
								time.Sleep(100 * time.Millisecond)
								if activate() {
									return
								}
							}
							slog.Warn("主窗口迟迟未就绪，放弃激活")
						}()
					}
				},
			}
		}
	} else {
		slog.Info("已关闭禁止多开（app.singleInstance=false）")
	}

	app := application.New(opts)

	// ── 自更新 ──
	// 未启用时 Setup 直接返回，不留 side effect；启用但配置不全时只告警，
	// 不让应用起不来 —— 更新坏了不该影响主功能。
	updMgr := update.New(app, cfg.Update, cfg.App.Version, releasePageURL(cfg.Update))
	if err := updMgr.Setup(); err != nil {
		slog.Error("自更新不可用（主功能不受影响）", "err", err)
	}
	updateSvc.BindManager(updMgr)

	// AI：Manager 不依赖 app，但发事件（流式增量）需要 app 实例
	aiSvc.BindApp(app)
	aiSvc.BindManager(aiMgr)
	// 托盘「远程设置」选设备时要给设置窗口发事件，需要 app 实例
	lanlinkSvc.AttachApp(app)

	// 窗口管理器需要 app 实例，所以放在 New 之后
	windowManager := window.NewManager(app, cfg.Windows)
	wmRef.Store(windowManager)     // 供单实例回调激活主窗口
	controlWM.Store(windowManager) // 受控浮窗的开关回调经它

	// 受控态机的 ticker（3 秒无事件关浮窗 / 10 秒自动解除暂停）。
	// context.Background：跟进程同生命周期，app.Run 退出进程就没了。
	go svcInputControl.Run(context.Background())

	// Wails 的 Service 在 New 时就注册了，但此时 app 还没建好。
	// 用一个全局 holder 把 manager 挂上去，第一次调用时绑定。
	window.Bind(windowManager)

	// ── 托盘常驻 ──
	//
	// 启动不打开任何窗口，只出托盘图标（AUTO_OPEN 调试开关仍在下面）。
	// 窗口关闭不退出（见 internal/window/manager.go），真退出只有托盘菜单里的
	// 「退出 LanLink」与 macOS 的 Cmd+Q。
	//
	// 回调都从 main 注入：tray 包不认识窗口管理器，也不认识 app 全局。
	//
	// 菜单里的设备项来自已配对记录；「截取对方屏幕」点设备后先取对方显示器
	// 列表——只有一台显示器就直接截，多台则把显示器列表放回菜单（二级子菜单）
	// 由用户选。失败一律 slog.Warn 留原因，不静默吞掉、不假成功。
	var (
		trayApp      *tray.Tray
		trayDisplays = map[string][]tray.Display{} // 设备 ID → 已取到的显示器列表
		// controlModes 设备 ID → 当前选中的键鼠控制模式（tray.ControlMode* 之一）。
		// 按 ID 存不按名字：改名后按名字存的勾会脱钩。
		controlModes = map[string]string{}
		// controlError 最近一次「键鼠控制未开始」的原因（空 = 没有失败）；托盘状态行显示它。
		controlError = ""
		// controlErrorLocal 该原因是否属于「本机缺辅助功能授权」：只有这种失败
		// 托盘原因行才可点（点了开系统设置）；对方操作权限禁止等其它原因不可点。
		controlErrorLocal bool
		trayMu            sync.Mutex
		// trayStopCh / stopTrayRefresh 停掉托盘周期刷新（OnQuit 里调用，声明提前）。
		trayStopCh      = make(chan struct{})
		trayStopOnce    sync.Once
		stopTrayRefresh = func() { trayStopOnce.Do(func() { close(trayStopCh) }) }
		// trayRemoteCache 托盘「共享目录」三级菜单第三层的目录缓存（设备 ID → 目录列表）。
		// 周期刷新里异步拉取，不阻塞菜单构建；见 tray_remote_shared.go。
		trayRemoteCache = newTrayRemoteShared()
	)

	// 挂载共享目录（remote_mount.go）是包级函数，把本机服务和目录缓存挂进去。
	remoteMountSvc = lanlinkSvc
	remoteMountCache = trayRemoteCache.snapshot
	// 挂载失败提示发给界面：窗口一个都没开时先开设置窗口再发，保证用户看得见。
	remoteMountWins = windowManager.List
	remoteMountOpen = windowManager.Open

	// deviceByID 托盘回调统一按设备 ID 命中设备（回调传的是 ID，不是名字）。
	//
	// 不按名字反查：已配对设备改名后，菜单显示的名字与 ListDevices 里的名字
	// 可能一时不同步（旧 peers.json + 旧菜单），按名字匹配就查不到，点击变成
	// 「没反应」、看起来像离线。发现层这次没看到它时，用 peers.json 里的
	// ID→记录兜底，保证改名/离线也不会找不到。
	deviceByID := func(id string) (services.Device, bool) {
		if id == "" {
			return services.Device{}, false
		}
		if lanlinkSvc != nil {
			for _, d := range lanlinkSvc.ListDevices() {
				if d.ID == id {
					if d.Name == "" {
						if p, ok := svcPeers.Get(id); ok {
							d.Name = p.Name
						}
					}
					return d, true
				}
			}
		}
		if svcPeers != nil {
			if p, ok := svcPeers.Get(id); ok {
				return services.Device{ID: p.ID, Name: p.Name, Addr: p.Addr, Paired: true}, true
			}
		}
		return services.Device{}, false
	}

	// clearControlByID 按设备 ID 清掉托盘上那台设备的键鼠控制勾（调用方须已持 trayMu）。
	//
	// controlModes 现在就是按设备 ID 存的（不再按名字存一层再反查）：改名后
	// 菜单显示名变了也不脱钩，设备离线后 ListDevices 查不到它时也照样能清。
	clearControlByID := func(id string) {
		if id == "" {
			return
		}
		delete(controlModes, id)
	}

	captureNow := func(deviceID, displayID, deviceName string) {
		path, err := lanlinkSvc.CaptureRemote(deviceID, displayID)
		if err != nil {
			slog.Warn("截取对方屏幕失败", "device", deviceName, "display", displayID, "err", err)
			return
		}
		slog.Info("截取对方屏幕已保存", "device", deviceName, "path", path)
	}

	buildTrayModel := func() tray.Model {
		// 在线判定与设置页 / MCP 同一口径：直接取 LanlinkService.ListDevices()
		// （它已合并「发现层在线」与「直连存活探测通过」两条）。以前这里只看
		// 发现层的 Peer.Online —— mDNS 收不到应答时直连探测明明通了，托盘仍
		// 显示「在线 0 台」、设备被置灰，与设置页的结论对不上。
		var devices []services.Device
		if lanlinkSvc != nil {
			devices = lanlinkSvc.ListDevices()
		}
		trayMu.Lock()
		var peersAll []pair.Peer
		if svcPeers != nil {
			peersAll = svcPeers.List()
		}
		devs, online := trayDeviceState(devices, peersAll, trayDisplays)
		trayMu.Unlock()
		// 共享目录：settings 里存的是 ~/ 相对写法，托盘菜单显示并打开时展开成绝对路径。
		var sharedDirs []string
		if sds, serr := lanlinkSvc.ListSharedDirs(); serr != nil {
			slog.Warn("读取共享目录列表失败", "err", serr)
		} else {
			for _, sd := range sds {
				abs, aerr := transfer.ExpandHome(sd.Path)
				if aerr != nil {
					slog.Warn("共享目录路径展开失败", "path", sd.Path, "err", aerr)
					continue
				}
				sharedDirs = append(sharedDirs, abs)
			}
		}
		trayMu.Lock()
		controlCopy := make(map[string]string, len(controlModes))
		for k, v := range controlModes {
			controlCopy[k] = v
		}
		ctrlErr := controlError
		ctrlErrLocal := controlErrorLocal
		trayMu.Unlock()
		// 截图保存目录：settings 里是 ~/ 写法，展开成绝对路径给「打开截图保存目录」用。
		var screenshotDir string
		if s, serr := settingsStore.Get(); serr == nil {
			if abs, aerr := transfer.ExpandHome(s.ScreenshotDir); aerr == nil {
				screenshotDir = abs
			}
		}
		return tray.Model{
			OnlineCount:   online,
			Devices:       devs,
			RemoteShared:  trayRemoteCache.snapshot(),
			SharedDirs:    sharedDirs,
			ScreenshotDir: screenshotDir,
			ControlModes:  controlCopy,
			ControlError:  ctrlErr,
			// 剪贴板窗口是否可用：以剪贴板历史存储是否真的建成为准（构造失败时
			// 菜单项应置灰，不能写死 true 让用户点了没反应）。
			ClipboardEnabled: svcClip != nil,
			// 只有「本机缺辅助功能授权」这类失败才把原因行做成可点（点了开系统设置）；
			// 对方操作权限为禁止、平台不支持等失败返回 nil，仍是不可点的状态行。
			OnOpenAccessibility: accessibilityRowAction(ctrlErrLocal),
			OnSendFiles: func(device string) {
				// 托盘回调跑在主线程：这里立刻返回，整段流程放 goroutine 里。
				// 以前在这一层用 time.Sleep 轮询等窗口出现，把主线程堵死、窗口
				// 根本建不出来（日志 550ms 后「无宿主窗口」），还顺手开了本机设置
				// 窗口——用户看到的是「点发送文件弹设置页、没有文件框」。
				startSendFiles(device, sendFilesDeps{
					device:  deviceByID,
					current: func() application.Window { return app.Window.Current() },
					all:     func() []application.Window { return app.Window.GetAll() },
					setHost: services.SetSendFilesHost,
					pick:    lanlinkSvc.PickSendFiles,
					send:    lanlinkSvc.SendFile,
				})
			},
			OnOpenScreenshotDir: func(dir string) {
				if err := openInFileManager(dir); err != nil {
					slog.Warn("打开截图保存目录失败", "dir", dir, "err", err)
				}
			},
			OnOpenSharedDir: func(dir string) {
				if err := openInFileManager(dir); err != nil {
					slog.Warn("在文件管理器中打开共享目录失败", "dir", dir, "err", err)
				}
			},
			OnControlDevice: func(device string, mode string) {
				dev, ok := deviceByID(device)
				if !ok {
					slog.Warn("键鼠控制：设备不在列表里", "device", device)
					return
				}
				if mode == tray.ControlModeOff {
					// 按设备 ID 清（不按名字）：名字撞了或设备离线时按名字删会留勾/误删。
					// 顺手把上次的失败原因清掉，否则原因行会一直挂在托盘上。
					trayMu.Lock()
					clearControlByID(dev.ID)
					controlError = ""
					controlErrorLocal = false
					trayMu.Unlock()
					lanlinkSvc.StopControl()
					slog.Info("键鼠控制已关闭", "device", dev.Name)
					if trayRefreshFn != nil {
						trayRefreshFn()
					}
					return
				}
				// 键鼠控制的平台权限引导（macOS「辅助功能」授权）在 control_permission.go。
				// 先把控制真正开起来（采集本机键鼠 → input.event），成功才打勾。
				if err := lanlinkSvc.StartControl(dev.ID, mode); err != nil {
					slog.Warn("键鼠控制未开始", "device", dev.Name, "mode", mode, "err", err)
					// 只有本机缺「辅助功能」授权才引导（弹系统授权对话框 + 把系统
					// 设置的辅助功能面板拉到前台，10 秒内重复失败只触发一次，放
					// goroutine 不堵托盘主线程）。对方操作权限禁止用的是同一个
					// err.input.permissionDenied，但不是本机缺授权，不引导。
					localPerm := errors.Is(err, input.ErrLocalPermission)
					if localPerm {
						triggerAccessibilityGuidance()
					}
					trayMu.Lock()
					controlError = err.Error()
					controlErrorLocal = localPerm
					clearControlByID(dev.ID)
					trayMu.Unlock()
					if trayRefreshFn != nil {
						trayRefreshFn()
					}
					return
				}
				trayMu.Lock()
				controlModes[dev.ID] = mode
				controlError = ""
				controlErrorLocal = false
				trayMu.Unlock()
				if trayRefreshFn != nil {
					trayRefreshFn()
				}
			},
			OnOpenSettings: func() {
				if err := windowManager.Open("settings"); err != nil {
					slog.Error("托盘打开设置窗口失败", "err", err)
				}
			},
			OnRemoteSettings: func(device string) {
				dev, ok := deviceByID(device)
				if !ok {
					slog.Warn("远程设置：设备不在列表里", "device", device)
					return
				}
				// 先记目标再开窗口：窗口没开时前端 mount 后自己来取；
				// 窗口已开时前端收到事件来取（同一个值，取一个清一个）。
				lanlinkSvc.SetRemoteSettingsTarget(dev.ID)
				if err := windowManager.Open("settings"); err != nil {
					slog.Error("托盘打开设置窗口失败", "err", err)
				}
			},
			OnOpenRemoteSharedDir: func(device, dir string) {
				dev, ok := deviceByID(device)
				if !ok {
					slog.Warn("共享目录：设备不在列表里", "device", device)
					return
				}
				// 改成 WebDAV 挂载到访达：同 (设备, 目录) 已挂载就直接 open，
				// 不重复挂；Windows 这一版只给一句明确提示。
				go openRemoteSharedDir(dev, dir)
			},
			OnViewClipboard: func() {
				if err := windowManager.Open("clipboard"); err != nil {
					slog.Error("托盘打开剪贴板窗口失败", "err", err)
				}
			},
			OnCaptureDisplay: func(device, displayID string) {
				dev, ok := deviceByID(device)
				if !ok {
					slog.Warn("截取对方屏幕：设备不在列表里", "device", device)
					return
				}
				captureNow(dev.ID, displayID, dev.Name)
			},
			OnCaptureScreen: func(device string) {
				dev, ok := deviceByID(device)
				if !ok {
					slog.Warn("截取对方屏幕：设备不在列表里", "device", device)
					return
				}
				ds, err := lanlinkSvc.RemoteDisplays(dev.ID)
				if err != nil {
					slog.Warn("取对方显示器列表失败", "device", dev.Name, "err", err)
					return
				}
				if len(ds) == 0 {
					slog.Warn("对方没有可用显示器", "device", dev.Name)
					return
				}
				if len(ds) == 1 {
					captureNow(dev.ID, ds[0].ID, dev.Name)
					return
				}
				items := make([]tray.Display, 0, len(ds))
				for _, d := range ds {
					label := d.Name
					if label == "" {
						label = tray.SprintfLabel(tray.KeyDisplayFormat, d.ID)
					}
					if d.Primary {
						label += tray.Label(tray.KeyPrimarySuffix)
					}
					label += fmt.Sprintf(" %dx%d", d.Width, d.Height)
					items = append(items, tray.Display{ID: d.ID, Label: label})
				}
				trayMu.Lock()
				trayDisplays[dev.ID] = items
				trayMu.Unlock()
				if trayRefreshFn != nil {
					trayRefreshFn()
				}
			},
			OnQuit: func() {
				slog.Info("托盘退出 LanLink")
				stopTrayRefresh()
				closeRemoteMounts()
				app.Quit()
			},
		}
	}

	// 启动时先按 resolveLocale() 的结果装上内置兜底文案（中文系统中文、其它
	// 英文），再用 locale.json 里前端上次推来的译文覆盖 —— 首次安装、
	// locale.json 还不存在、窗口也还没开过时，托盘也按系统语言显示，
	// 不会退回中文。
	tray.SetLocaleBase(appSvc.CurrentLocale())
	if st := services.LoadLocaleState(appSvc.LocaleDir); st.Locale != "" && len(st.Labels) > 0 {
		tray.SetLabels(st.Labels)
	}
	trayApp = tray.New(app, buildTrayModel())
	traySetState = trayApp.SetState
	trayRefreshFn = func() { trayApp.Refresh(buildTrayModel()) }

	// 设置 / 共享目录写入成功后立刻重画托盘并发事件给窗口：
	// 以前这两处没有任何回调，改了设置要等 5 秒周期刷新（而指纹里又不含
	// 共享目录/截图目录），远程改完更是本机界面与托盘都不动。
	// 回调都在各自 Store 的锁外执行，走现成的 trayRefreshFn，不新起 goroutine。
	onLocalConfigChanged := func() {
		if trayRefreshFn != nil {
			trayRefreshFn()
		}
		if lanlinkSvc != nil {
			lanlinkSvc.EmitSettingsChanged()
			// 本机主动改设置 / 共享目录也要告诉已配对设备：对方开着远程设置面板或
			// 共享目录面板时靠这条 settings.changed 重拉。这里只排去抖定时器立即
			// 返回（回调在 Store 锁外，但也不能同步调 pair.Call 卡住写盘路径）。
			lanlinkSvc.NotifyPairedPeersSettingsChanged()
		}
	}
	if settingsStore != nil {
		settingsStore.SetOnChange(onLocalConfigChanged)
	}
	if svcSharedStore != nil {
		svcSharedStore.SetOnChange(onLocalConfigChanged)
	}

	// 托盘在线状态的周期刷新：直连存活探测的结果不会主动推给托盘（探通只写进
	// Liveness 的在线表），所以每 5 秒重算一次模型，发现「在线数/某台设备的在线
	// 态」变了才 Refresh。用指纹比对是为了没事不重建菜单（重建会打断正开着的
	// 菜单）；退出时 close(trayStopCh) 让这个 goroutine 干净退出，不再碰菜单 API。
	// 停止入口 trayStopCh / stopTrayRefresh 在外层 var 块声明（OnQuit 里面要用）。
	defer stopTrayRefresh()
	go func() {
		tick := time.NewTicker(trayOnlineRefreshInterval)
		defer tick.Stop()
		last := ""
		for {
			select {
			case <-trayStopCh:
				return
			case <-tick.C:
			}
			m := buildTrayModel()
			// 异步拉「在线且缓存里没有」的设备的共享目录列表（不阻塞菜单构建）；
			// 成功后写缓存并触发重画，失败只记一次 Warn 并退避 30 秒。
			var pe []pair.Peer
			if svcPeers != nil {
				pe = svcPeers.List()
			}
			var dvs []services.Device
			if lanlinkSvc != nil {
				dvs = lanlinkSvc.ListDevices()
			}
			trayRemoteCache.refresh(dvs, pe, func(id string) ([]shared.Entry, error) {
				return lanlinkSvc.RemoteSharedDirs(id)
			}, func() {
				if trayRefreshFn != nil {
					trayRefreshFn()
				}
			})
			// 已挂载的共享目录：设备离线 / 目录被对方移除时卸载并清挂载点。
			syncRemoteMounts(dvs)
			key := trayModelKey(m)
			if key == last {
				continue
			}
			last = key
			if trayRefreshFn != nil {
				trayRefreshFn()
			}
		}
	}()

	// 控制自己中止（连续发送失败 / 采样器报错）：清掉托盘的勾并把原因挂到状态行。
	// 主动停止（用户点「关闭」）不会走到这里 —— StopControl 已经改了代次。
	lanlinkSvc.OnControlEnd(func(st services.ControlState) {
		if st.Active {
			return
		}
		trayMu.Lock()
		clearControlByID(st.DeviceID)
		if st.LastError != "" {
			controlError = st.LastError
			// 来源是 ControlState.LocalPermission（控制结束时按
			// errors.Is(runErr, input.ErrLocalPermission) 判定），不能用错误
			// 文案匹配：对方设备缺授权时文案里也有 PermissionHint，但那不是
			// 本机缺授权，点了开本机系统设置没用。
			controlErrorLocal = st.LocalPermission
		}
		trayMu.Unlock()
		if trayRefreshFn != nil {
			trayRefreshFn()
		}
	})

	// 调试开关：AUTO_OPEN=settings 启动后自动打开指定窗口。
	//
	// 必须在 app.Run() 已经跑起来之后再开。在 Run() 之前调 NewWithOptions
	// 时，窗口对象建出来了但原生窗口还没准备好 —— 结果是「创建成功但看不见」，
	// 日志里连报错都没有，很难查。
	//
	// 试过 OnApplicationEvent(ApplicationStarted) 等事件，实测不触发；
	// 简单等一小会儿反而可靠。这只是调试开关，不值得为它引入调度机制。
	if autoOpen := os.Getenv("AUTO_OPEN"); autoOpen != "" {
		go func() {
			time.Sleep(800 * time.Millisecond)
			if err := windowManager.Open(autoOpen); err != nil {
				slog.Error("AUTO_OPEN 打开窗口失败", "name", autoOpen, "err", err)
			}
		}()
	}

	// 退出时关掉本地服务，别留悬挂的 listener
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	}()

	_ = apiMgr // 业务按需取用：apiMgr.Get("example")

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// userDataDir 用户配置目录。AI 设置、密钥都放这里（0600）。
//
// 三个候选依次退让：标准配置目录 → 可执行文件旁边 → 当前目录。
// 拿不到目录不该让应用起不来，最坏情况只是设置存不住。
//
// 注意：setupLogging 里有一份相似的推导。刻意没抽公共函数 ——
// 那里面还带着「文件写不进去就换下一个」的循环，语义不一样。
func userDataDir() string {
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, appName)
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	return "."
}

// instanceID 单实例锁的标识。
//
// 必须稳定且唯一 —— 改了它等于放开多开。优先用 identifier（它本来就是
// 全局唯一的 bundle id）；没配才退化到应用名。
//
// 调试期两个实例会互抢锁（wails3 dev 起的和装好的正式版用同一个 ID）：
//
//	APP_INSTANCE_ID=myapp.dev   # 临时换一个锁
//	wails3 dev -tags dev        # 或加构建标签，自动加 .dev 后缀
func instanceID(cfg *config.Config) string {
	if v := strings.TrimSpace(os.Getenv("APP_INSTANCE_ID")); v != "" {
		return v
	}
	base := strings.TrimSpace(cfg.App.Identifier)
	if base == "" {
		base = strings.TrimSpace(cfg.App.Name)
	}
	if base == "" {
		base = appName
	}
	if devBuild {
		base += ".dev"
	}
	return base
}

// warnFixedPort 检查「关闭多开 + 固定端口」这个会打架的组合。
//
// 内嵌服务默认用 127.0.0.1:0（系统分配），所以正常情况下碰不到这个问题。
// 只有当用户既关了多开、又把端口写成固定值时才需要提醒 ——
// 那时第二个实例会因为端口被占而监听失败，而它自己也察觉不到原因。
//
// 没用内嵌服务（server.enabled=false）的应用与这条无关。
func warnFixedPort(cfg *config.Config) {
	if cfg.App.SingleInstanceOrDefault() || !cfg.Server.Enabled {
		return
	}
	_, port, err := net.SplitHostPort(cfg.Server.Addr)
	if err != nil || port == "" || port == "0" {
		return
	}
	slog.Warn("已关闭禁止多开，但内嵌服务用了固定端口：多开时第二个实例会监听失败",
		"addr", cfg.Server.Addr,
		"建议", "把 server.addr 的端口写回 0（系统分配），或重新开启 app.singleInstance")
}

// releasePageURL 在最坏情况下给前端一个能点的地址。
// github provider 正常会从 release metadata 里取到 htmlURL，这个只是兜底：
// 比如首次检查失败、或者 endpoint provider 没提供发布页字段时。
func releasePageURL(cfg config.Update) string {
	if cfg.Repository != "" {
		return "https://github.com/" + cfg.Repository + "/releases/latest"
	}
	return cfg.ManifestURL
}

// appName 用作配置目录名。应用改名时只改这一处。
const appName = "lanlink"

// ignoreWriteErr 包一层 writer，吞掉写入错误。
//
// 专给 Windows GUI 下的 os.Stderr 用：那个句柄无效，每次写都报错，而
// io.MultiWriter 的语义是「任何一个 writer 报错就整体失败、不再往下写」，
// 会把真正需要写的日志文件一起拖死。
type ignoreWriteErr struct{ w io.Writer }

func (i ignoreWriteErr) Write(p []byte) (int, error) {
	n, _ := i.w.Write(p)
	if n == 0 {
		return len(p), nil // 假装成功，别让 MultiWriter 短路
	}
	return n, nil
}

// setupLogging 把日志同时写进文件和控制台。
//
// 为什么必须有文件：Windows 构建带 -H windowsgui，进程没有控制台，os.Stderr
// 是无效句柄 —— 只写 stderr 等于日志直接蒸发。而自更新在 Windows 上是全自动
// 静默执行的（下载、替换、重启一气呵成），没有日志就完全无法判断它到底跑没跑、
// 失败在哪一步。
//
// 顺序极其关键：文件放前面。曾经写成 io.MultiWriter(os.Stderr, f)，结果
// stderr 写失败把 MultiWriter 短路，日志文件虽然被创建出来，却永远 0 字节 ——
// OpenFile 也没报错，看起来一切正常。这个 bug 让一次自动更新故障排查了整整
// 一个晚上。
//
// 返回的路径供调用方写进日志；拿不到就返回空串，不能因为日志写不了让应用起不来。
func setupLogging() string {
	lvl := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		lvl = slog.LevelDebug
	}
	handlerOpts := &slog.HandlerOptions{Level: lvl}

	var candidates []string
	if dir, err := os.UserConfigDir(); err == nil {
		candidates = append(candidates, filepath.Join(dir, appName))
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Dir(exe))
	}

	for _, dir := range candidates {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			continue
		}
		f, err := os.OpenFile(filepath.Join(dir, "app.log"),
			os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			continue
		}
		w := io.MultiWriter(f, ignoreWriteErr{os.Stderr})
		log.SetOutput(w)
		slog.SetDefault(slog.New(slog.NewTextHandler(w, handlerOpts)))
		return filepath.Join(dir, "app.log")
	}

	// 全都写不了：至少还能往控制台输出（开发环境可见）
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, handlerOpts)))
	return ""
}

func init() {
	logPath := setupLogging()
	if logPath != "" {
		slog.Info("日志已启用", "path", logPath)
	} else {
		slog.Warn("日志文件不可用，仅输出到控制台（Windows GUI 下将看不到任何日志）")
	}
}

// bootOSGuard 启动前的系统版本门槛。
//
// Windows 10 以下直接退出，并弹一个原生提示框 ——
// 界面依赖 WebView2，老系统上没有运行时，硬跑只会白窗口或闪退，
// 用户看到的是「这软件坏了」。GUI 程序没有控制台，所以必须弹框。
//
// 非 Windows 平台恒为通过（开发机是 macOS，不受影响）。
func bootOSGuard() error {
	if err := platform.Check(); err != nil {
		slog.Error("系统版本不受支持", "err", err)
		platform.Warn("LanLink", err.Error())
		return err
	}
	return nil
}

// ── 升级自检 / 演练（可选开关，不影响正常启动）───────────────

// mcpLocal 本机执行器：host 用本机显示名（settings.deviceName → 主机名），
// 日志路径指向 setupLogging 写的 app.log。
func mcpLocal(settingsStore *settings.Store) *mcp.Local {
	name := ""
	if settingsStore != nil {
		if s, err := settingsStore.Get(); err == nil {
			name = strings.TrimSpace(s.DeviceName)
		}
	}
	if name == "" {
		if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
			name = h
		} else {
			name = "lanlink"
		}
	}
	return &mcp.Local{
		Host:    name,
		LogPath: func() string { return filepath.Join(userDataDir(), "app.log") },
	}
}

// runMCPStdio `lanlink mcp:stdio`：MCP stdio 传输。
//
// stdout 是协议通道，所以这里只往 stderr/日志文件写过程信息；
// 身份/配对记录读不到就按「只能操作本机」运行（node 留空仍可用），
// 跨机调用会如实返回错误码，不静默。
func runMCPStdio() int {
	settingsStore, serr := settings.New("")
	if serr != nil {
		slog.Warn("本机设置不可用，按默认值运行", "err", serr)
	}
	ident, ierr := pair.LoadOrCreateIdentity("")
	if ierr != nil {
		slog.Warn("本机身份不可用，跨机工具不可用", "err", ierr)
		ident = nil
	}
	pstore, perr := pair.OpenPeers("")
	if perr != nil {
		slog.Warn("配对记录不可用，跨机工具不可用", "err", perr)
		pstore = nil
	}
	svc := &mcp.Service{
		Local: mcpLocal(settingsStore),
		Peers: pstore,
		Ident: ident,
		Log:   slog.Default(),
		// 第三批工具：截屏与发文件（stdio 子进程里同样可用；node 留空 = 本机）。
		Shot:       screenshot.New(screenshot.Options{Settings: settingsStore, Logger: slog.Default()}),
		ShotRemote: remote.NewClient(ident, settingsStore, slog.Default()),
		Sender:     transfer.NewSender(ident, pstore, transfer.SenderOptions{Logger: slog.Default()}),
		// 第四批工具：界面结构（window.list / ui.tree / ui.find）。
		UI: uiapi.New(uiapi.Options{Logger: slog.Default()}),
	}
	slog.Info("MCP stdio 启动", "tools", len(mcp.ToolNames), "peers", func() int {
		if pstore == nil {
			return 0
		}
		return len(pstore.List())
	}())
	if err := mcp.RunStdio(context.Background(), svc); err != nil {
		slog.Error("MCP stdio 退出", "err", err)
		return 1
	}
	return 0
}

func hasArg(args []string, want string) bool {
	for _, a := range args {
		if strings.TrimSpace(a) == want {
			return true
		}
	}
	return false
}

// runUpdateProbe 打印一行 JSON 结果退出。
// 0 = 检查成功（有无更新都算成功），1 = 检查失败（网络/限流/配置错）。
func runUpdateProbe() int {
	cfg, err := loadConfig()
	if err != nil {
		slog.Error("配置加载失败", "err", err)
		return 1
	}

	platform, arch, current := runtime.GOOS, runtime.GOARCH, cfg.App.Version
	for i, a := range os.Args {
		next := func() string {
			if i+1 < len(os.Args) {
				return os.Args[i+1]
			}
			return ""
		}
		switch a {
		case "--platform":
			if v := next(); v != "" {
				platform = v
			}
		case "--arch":
			if v := next(); v != "" {
				arch = v
			}
		case "--current":
			if v := next(); v != "" {
				current = v
			}
		}
	}

	res := update.Probe(context.Background(), cfg.Update, current, platform, arch)
	stdout, _ := json.MarshalIndent(res, "", "  ")
	os.Stdout.Write(stdout)
	os.Stdout.Write([]byte("\n"))
	if res.Err != "" {
		return 1
	}
	return 0
}

// runUpdateInstall 真的执行一次更新：
//
//	Windows → 下载、校验、替换运行中的 exe、重启
//	macOS   → 下载 dmg、校验、交给系统打开（挂载），之后用户自己拖进应用程序
func runUpdateInstall() int {
	cfg, err := loadConfig()
	if err != nil {
		slog.Error("配置加载失败", "err", err)
		return 1
	}
	if !cfg.Update.Enabled {
		slog.Error("自更新未启用（update.enabled=false）")
		return 1
	}

	app := application.New(application.Options{
		Name: appName,
		Services: []application.Service{
			application.NewService(&services.WindowService{}),
		},
	})
	mgr := update.New(app, cfg.Update, cfg.App.Version, releasePageURL(cfg.Update))
	if err := mgr.Setup(); err != nil {
		slog.Error("初始化更新器失败", "err", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	res, err := mgr.Check(ctx)
	if err != nil {
		slog.Error("检查更新失败", "err", err)
		return 1
	}
	if res == nil || !res.Available {
		slog.Info("没有可用更新，无需安装")
		return 0
	}
	slog.Info("发现新版本，开始安装", "version", res.Version)
	if err := mgr.Install(ctx); err != nil {
		slog.Error("安装失败", "err", err)
		return 1
	}
	return 0
}

// openInFileManager 用系统文件管理器打开一个目录（macOS open / Windows explorer）。
func openInFileManager(dir string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", dir)
	case "windows":
		cmd = exec.Command("explorer", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("调 %s 打开 %s 失败：%w", cmd.Path, dir, err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// hostWindowDeps 是 resolveHostWindow 的外部依赖，做成函数字段便于单测注入。
// 真跑时接的是 application.Get().Window 的 Current/GetAll 与 windowManager.Open。
type hostWindowDeps struct {
	current func() application.Window
	all     func() []application.Window
}

// resolveHostWindow 取「发送文件」对话框的宿主窗口（对话框挂到窗口上才会前置）。
//
// 两路：当前活动窗口 → 任一已存在窗口。都没有就返回 (nil, false)，调用方
// 直接以无宿主方式弹对话框并记一行日志。
//
// 这里**不再**为找宿主窗口去打开设置窗口、也不再同步 sleep 轮询：那段代码跑在
// 托盘回调（主线程）上，轮询会把主线程堵死、窗口建不出来，而且顺带弹出本机
// 设置页——用户看到的是「点发送文件弹设置窗口、没有文件框」。
func resolveHostWindow(d hostWindowDeps) (application.Window, bool) {
	if d.current != nil {
		if w := d.current(); w != nil {
			return w, true
		}
	}
	if d.all != nil {
		for _, w := range d.all() {
			if w != nil {
				return w, true
			}
		}
	}
	return nil, false
}

// sendFilesDeps 是「托盘发送文件」流程的外部依赖，做成函数字段便于单测注入。
type sendFilesDeps struct {
	device  func(id string) (services.Device, bool)
	current func() application.Window
	all     func() []application.Window
	setHost func(application.Window)
	pick    func() ([]string, error)
	send    func(deviceID string, paths []string) (string, error)
}

// startSendFiles 立刻返回，整段「取宿主窗口 → 弹选择器 → 发送」放 goroutine。
//
// 必须异步：托盘回调在主线程，选择器内部 InvokeSyncWithResultAndError 也要抢
// 主线程（dispatchOnMainThread + Wait），同步跑会互相等死；早先的 time.Sleep
// 轮询更是把主线程直接堵住。
//
// 绝不打开设置窗口：发送文件与设置页无关，之前第三路兜底「没窗口就 Open
// settings 再等它出现」既多余又是这次故障的直接原因。
func startSendFiles(device string, d sendFilesDeps) {
	go runSendFiles(device, d)
}

// runSendFiles 是 startSendFiles 的同步主体（单测直接调它）。
func runSendFiles(device string, d sendFilesDeps) {
	if d.device == nil {
		return
	}
	dev, ok := d.device(device)
	if !ok {
		slog.Warn("发送文件：设备不在列表里", "device", device)
		return
	}
	slog.Info("发送文件：开始选择文件", "device", dev.Name)
	host, hasHost := resolveHostWindow(hostWindowDeps{current: d.current, all: d.all})
	if !hasHost {
		slog.Warn("发送文件：无宿主窗口，对话框可能不前置", "device", dev.Name)
	} else {
		slog.Info("发送文件：对话框宿主窗口", "device", dev.Name, "window", host.Name())
	}
	// 宿主窗口经带外通道交给 PickSendFiles（绑定方法签名不能带 Go 参数），
	// 对话框才会 AttachToWindow 前置。
	if d.setHost != nil {
		d.setHost(host)
	}
	var (
		paths []string
		derr  error
	)
	if d.pick != nil {
		paths, derr = d.pick()
	}
	if d.setHost != nil {
		d.setHost(nil)
	}
	if derr != nil {
		slog.Warn("发送文件：打开文件选择器失败", "device", dev.Name, "err", derr)
		return
	}
	if len(paths) == 0 {
		if !hasHost {
			slog.Info("发送文件：没有选中文件（无宿主窗口，对话框可能未弹出）", "device", dev.Name)
		} else {
			slog.Info("发送文件：没有选中文件（用户取消选择）", "device", dev.Name)
		}
		return
	}
	slog.Info("发送文件：已选文件", "device", dev.Name, "count", len(paths))
	for _, p := range paths {
		if d.send == nil {
			break
		}
		if _, serr := d.send(dev.ID, []string{p}); serr != nil {
			slog.Warn("发送文件失败", "device", dev.Name, "path", p, "err", serr)
		}
	}
}
