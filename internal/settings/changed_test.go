package settings

import (
	"context"
	"encoding/json"
	"testing"
)

// settings.changed 请求处理：来自已配对来源（KnownPeer 返回 true）时触发通知。
func TestHandleChangedNotifiesKnownPeer(t *testing.T) {
	st, _ := newStore(t)
	var got []string
	rs := NewRemoteService(st, RemoteServiceOptions{
		KnownPeer:     func(id string) bool { return id == "peer-a" },
		OnPeerChanged: func(id string) { got = append(got, id) },
	})
	body, _ := json.Marshal(map[string]string{"id": "peer-a"})
	out, err := rs.handleChanged(context.Background(), body)
	if err != nil {
		t.Fatalf("已配对来源的 settings.changed 应成功：%v", err)
	}
	if len(got) != 1 || got[0] != "peer-a" {
		t.Fatalf("应触发一次通知（peer-a），得 %v", got)
	}
	if out == nil {
		t.Fatal("应回一个简短的 ok 响应")
	}
}

// 来源设备 ID 不在已配对表里：不触发通知（不改任何状态），返回错误。
func TestHandleChangedUnknownPeerDoesNotNotify(t *testing.T) {
	st, _ := newStore(t)
	n := 0
	rs := NewRemoteService(st, RemoteServiceOptions{
		KnownPeer:     func(id string) bool { return id == "peer-a" },
		OnPeerChanged: func(string) { n++ },
	})
	body, _ := json.Marshal(map[string]string{"id": "unknown"})
	if _, err := rs.handleChanged(context.Background(), body); err == nil {
		t.Fatal("未知来源的 settings.changed 应被拒收")
	}
	if n != 0 {
		t.Fatalf("未知来源不应触发通知，得 %d 次", n)
	}
}

// 缺设备 ID / 非法 JSON：不触发通知。
func TestHandleChangedBadPayload(t *testing.T) {
	st, _ := newStore(t)
	n := 0
	rs := NewRemoteService(st, RemoteServiceOptions{
		OnPeerChanged: func(string) { n++ },
	})
	if _, err := rs.handleChanged(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("缺设备 ID 应报错")
	}
	if _, err := rs.handleChanged(context.Background(), json.RawMessage(`not-json`)); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
	if n != 0 {
		t.Fatalf("无效负载不应触发通知，得 %d 次", n)
	}
}
