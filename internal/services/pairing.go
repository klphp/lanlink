package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// 配对（一次性文本码）给前端的门面方法。
//
// 错误码沿用 err.<域>.<名>：码错 / 过期 / 已用过 / 设备找不到 / 网络不通各给一个，
// 前端按错误码显示文案，不自己校验码的格式。

// ErrPairingUnavailable 配对服务没起来（身份/配对记录/端口任一步失败）。
var ErrPairingUnavailable = errors.New("err.pair.unavailable")

// ErrDeviceNotFound 设备 ID 既不在发现列表里也不在配对记录里。
var ErrDeviceNotFound = errors.New("err.lanlink.deviceNotFound")

// MyDevice 本机身份（界面用来显示自己的设备名与公钥指纹）。
type MyDevice struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

// MyDevice 返回本机的设备 ID、名称与公钥指纹。
func (s *LanlinkService) MyDevice() (MyDevice, error) {
	if s == nil || s.ident == nil {
		return MyDevice{}, ErrUnavailable
	}
	return MyDevice{
		ID:          s.ident.ID,
		Name:        s.deviceName(),
		Fingerprint: pair.Fingerprint(s.ident.PublicKey),
	}, nil
}

// StartPairing 生成并返回本机的一次性配对码（6 位数字，默认 5 分钟有效）。
// 第二次调用会作废上一个码。返回的 expiresAt 是 RFC3339（UTC）。
func (s *LanlinkService) StartPairing() (string, string, error) {
	if s == nil || s.pairing == nil {
		return "", "", ErrPairingUnavailable
	}
	code, exp, err := s.pairing.StartPairing(pair.PairTTL)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrPairingUnavailable, err)
	}
	return code, exp.UTC().Format(time.RFC3339), nil
}

// PairWith 用对方的配对码 + 设备 ID（来自 discovery）发起配对。
//
// 地址取发现层看到的那台设备（host 部分，端口固定走配对端口）；设备 ID 找不到
// 返回 err.lanlink.deviceNotFound。码不对/过期/已用过由 pair 层给明确错误码
// （err.pair.badCode / err.pair.codeExpired / err.pair.codeUsed），网络不通
// 返回 err.pair.dialFailed。
func (s *LanlinkService) PairWith(code string, deviceID string) error {
	if s == nil || s.ident == nil || s.peers == nil {
		return ErrPairingUnavailable
	}
	id := strings.TrimSpace(deviceID)
	code = strings.TrimSpace(code)
	if id == "" {
		return fmt.Errorf("%w：缺少设备 ID", ErrDeviceNotFound)
	}
	addr := s.pairAddr
	if addr == "" {
		if s.disc == nil {
			return fmt.Errorf("%w: %s", ErrDeviceNotFound, id)
		}
		p, ok := s.disc.Get(id)
		if !ok || p.Addr == "" {
			return fmt.Errorf("%w: %s", ErrDeviceNotFound, id)
		}
		if p.PairPort <= 0 {
			// 端口现由系统分配，广播里没带实际配对端口就不能拿默认常量去猜。
			return fmt.Errorf("%w：%s 的广播未带配对端口", ErrDeviceNotFound, id)
		}
		addr = net.JoinHostPort(p.Addr, strconv.Itoa(p.PairPort))
	}
	if _, err := pair.PairAtWithPort(context.Background(), addr, s.ident, s.peers, code, s.deviceName(), s.trustPort); err != nil {
		return err
	}
	return nil
}

// Unpair 从本机配对记录里删掉一台设备（只删本机这份）。
func (s *LanlinkService) Unpair(deviceID string) error {
	if s == nil || s.peers == nil {
		return ErrUnavailable
	}
	id := strings.TrimSpace(deviceID)
	if !s.peers.IsPaired(id) {
		return fmt.Errorf("%w: %s", ErrDeviceNotPaired, id)
	}
	if err := s.peers.Remove(id); err != nil {
		return fmt.Errorf("err.pair.unpairFailed: %w", err)
	}
	return nil
}

// deviceName 本机显示名：设置里的 deviceName，留空退回启动时的 hostname，
// 再退回 "lanlink"。
func (s *LanlinkService) deviceName() string {
	if s.settings != nil {
		if v, err := s.settings.Get(); err == nil {
			if n := strings.TrimSpace(v.DeviceName); n != "" {
				return n
			}
		}
	}
	if s.fallbackName != "" {
		return s.fallbackName
	}
	return "LanLink"
}
