package services

import (
	"errors"
	"fmt"
	"testing"

	"github.com/klphp/lanlink/internal/input"
	"github.com/klphp/lanlink/internal/pair"
)

// 采集协程结束时按 errors.Is(err, input.ErrLocalPermission) 分类，不看文案：
// 「对方设备缺辅助功能授权」返回的文案里同样带 input.PermissionHint，但不能
// 判成本机缺授权（托盘原因行可点会点开本机辅助功能面板，点了没用）。
func TestRecordRunErrLocalPermissionClassification(t *testing.T) {
	remoteDenied := fmt.Errorf("%w：%s", input.ErrPermissionDenied, input.PermissionHint)
	localDenied := fmt.Errorf("%w：%s", input.ErrLocalPermission, input.PermissionHint)

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"对方设备缺授权（文案带 PermissionHint）", remoteDenied, false},
		{"本机缺授权", localDenied, true},
		{"发送失败", errors.New("dial tcp 127.0.0.1:1: connect: connection refused"), false},
		{"平台不支持", fmt.Errorf("%w：采集后端不可用", input.ErrUnsupported), false},
	}
	for _, c := range cases {
		var st ControlState
		st.recordRunErr(c.err)
		if st.LocalPermission != c.want {
			t.Errorf("%s：LocalPermission = %v，期望 %v", c.name, st.LocalPermission, c.want)
		}
		if c.err == nil {
			if st.LastError != "" {
				t.Errorf("%s：LastError 应为空，得 %q", c.name, st.LastError)
			}
			continue
		}
		if st.LastError != c.err.Error() {
			t.Errorf("%s：LastError = %q，期望原错误文案", c.name, st.LastError)
		}
	}
}

// 采集后端不可用（ErrUnsupported）要原样透传，不能包成 ErrLocalPermission：
// 否则 errors.Is(err, ErrUnsupported) 丢失，还会误触发本机辅助功能授权引导。
func TestStartControlUnsupportedNotWrappedAsLocalPermission(t *testing.T) {
	svc, _ := ctlTestService(t)
	peer := pair.Peer{ID: "dev-unsup", Name: "Mac-U", PubKey: testPubKey, Addr: "127.0.0.1:1"}
	if err := svc.peers.Add(peer); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	svc.ctl.sampler = &ctlSampler{perm: false, perr: fmt.Errorf("%w：采集后端不可用", input.ErrUnsupported)}

	err := svc.StartControl(peer.ID, "键盘控制")
	if err == nil {
		t.Fatal("后端不可用时 StartControl 应返回错误")
	}
	if !errors.Is(err, input.ErrUnsupported) {
		t.Errorf("应保留 ErrUnsupported：%v", err)
	}
	if errors.Is(err, input.ErrLocalPermission) {
		t.Errorf("撤销/不支持不该被包成本机缺授权：%v", err)
	}
}
