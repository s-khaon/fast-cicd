// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/notify"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func (f *fakeStore) CreateNotificationChannel(_ context.Context, ch model.NotificationChannel) (model.NotificationChannel, error) {
	if f.notifications == nil {
		f.notifications = map[uuid.UUID]model.NotificationChannel{}
	}
	ch.CreatedAt = time.Unix(1000, 0)
	ch.UpdatedAt = ch.CreatedAt
	ch.HasSecret = ch.SecretEnc != ""
	f.notifications[ch.ID] = ch
	return ch, nil
}

func (f *fakeStore) UpdateNotificationChannel(_ context.Context, ch model.NotificationChannel) (model.NotificationChannel, error) {
	if _, ok := f.notifications[ch.ID]; !ok {
		return model.NotificationChannel{}, store.ErrNotFound
	}
	ch.UpdatedAt = time.Unix(1000, 0)
	ch.HasSecret = ch.SecretEnc != ""
	f.notifications[ch.ID] = ch
	return ch, nil
}

func (f *fakeStore) DeleteNotificationChannel(_ context.Context, spaceID, channelID uuid.UUID) error {
	ch, ok := f.notifications[channelID]
	if !ok || ch.SpaceID != spaceID {
		return store.ErrNotFound
	}
	delete(f.notifications, channelID)
	return nil
}

func (f *fakeStore) GetNotificationChannel(_ context.Context, spaceID, channelID uuid.UUID) (model.NotificationChannel, error) {
	ch, ok := f.notifications[channelID]
	if !ok || ch.SpaceID != spaceID {
		return model.NotificationChannel{}, store.ErrNotFound
	}
	return ch, nil
}

func (f *fakeStore) ListNotificationChannels(_ context.Context, spaceID uuid.UUID, projectID *uuid.UUID) ([]model.NotificationChannel, error) {
	out := []model.NotificationChannel{}
	for _, ch := range f.notifications {
		if ch.SpaceID != spaceID {
			continue
		}
		if ch.ProjectID == nil {
			out = append(out, ch)
			continue
		}
		if projectID != nil && *ch.ProjectID == *projectID {
			out = append(out, ch)
		}
	}
	if out == nil {
		out = []model.NotificationChannel{}
	}
	return out, nil
}

func (f *fakeStore) UpdateNotificationChannelResult(_ context.Context, channelID uuid.UUID, status, message string) error {
	ch, ok := f.notifications[channelID]
	if !ok {
		return store.ErrNotFound
	}
	ch.LastStatus = status
	ch.LastError = message
	now := time.Unix(1000, 0)
	ch.LastSentAt = &now
	f.notifications[channelID] = ch
	return nil
}

// fakeNotifySender 记录发送内容，用于断言事件是否被推送。
type fakeNotifySender struct {
	mu   sync.Mutex
	kind []string
	msgs []notify.Message
	err  error
}

func (f *fakeNotifySender) Send(_ context.Context, kind, _, _ string, msg notify.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kind = append(f.kind, kind)
	f.msgs = append(f.msgs, msg)
	return f.err
}

func (f *fakeNotifySender) calls() []notify.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]notify.Message{}, f.msgs...)
}

func (f *fakeNotifySender) waitFor(t *testing.T, want int) []notify.Message {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if msgs := f.calls(); len(msgs) >= want {
			return msgs
		}
		time.Sleep(20 * time.Millisecond)
	}
	return f.calls()
}

func TestNotificationChannelCRUDAndSecretMasking(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, _ := newM2Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()

	created := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/notifications", map[string]any{
		"kind": model.NotifyKindFeishu, "name": "发布群",
		"target": "https://open.feishu.cn/open-apis/bot/v2/hook/xxx",
		"secret": "sign-secret",
		"events": []string{model.NotifyEventDeploySucceeded, model.NotifyEventDeployFailed, model.NotifyEventDeployFailed},
	}, token)
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d body=%s", created.Code, created.Body.String())
	}
	if strings.Contains(created.Body.String(), "sign-secret") {
		t.Fatalf("接口不能回显签名密钥: %s", created.Body.String())
	}
	var resp struct {
		Channel model.NotificationChannel `json:"channel"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Channel.HasSecret || !resp.Channel.Enabled {
		t.Fatalf("channel = %+v", resp.Channel)
	}
	if len(resp.Channel.Events) != 2 {
		t.Fatalf("events 必须去重: %+v", resp.Channel.Events)
	}
	stored := st.notifications[resp.Channel.ID]
	if stored.SecretEnc == "" || strings.Contains(stored.SecretEnc, "sign-secret") {
		t.Fatalf("密钥必须以密文保存: %q", stored.SecretEnc)
	}

	list := doRequest(t, h, http.MethodGet, "/api/v1/spaces/"+spaceID.String()+"/notifications", nil, token)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), "发布群") {
		t.Fatalf("list = %d body=%s", list.Code, list.Body.String())
	}
	if strings.Contains(list.Body.String(), "sign-secret") {
		t.Fatal("列表不能回显签名密钥")
	}

	// 校验失败：非法 webhook 地址
	bad := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/notifications", map[string]any{
		"kind": model.NotifyKindFeishu, "target": "not-a-url", "events": []string{model.NotifyEventBuildSucceeded},
	}, token)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid target = %d body=%s", bad.Code, bad.Body.String())
	}

	// 更新时不传 secret 应保留原密文
	updated := doRequest(t, h, http.MethodPatch, "/api/v1/spaces/"+spaceID.String()+"/notifications/"+resp.Channel.ID.String(), map[string]any{
		"name": "发布群-2", "events": []string{model.NotifyEventDeploySucceeded}, "enabled": false,
	}, token)
	if updated.Code != http.StatusOK {
		t.Fatalf("update = %d body=%s", updated.Code, updated.Body.String())
	}
	stored = st.notifications[resp.Channel.ID]
	if stored.SecretEnc == "" || stored.Name != "发布群-2" || stored.Enabled {
		t.Fatalf("更新结果 = %+v", stored)
	}

	deleted := doRequest(t, h, http.MethodDelete, "/api/v1/spaces/"+spaceID.String()+"/notifications/"+resp.Channel.ID.String(), map[string]any{}, token)
	if deleted.Code != http.StatusOK {
		t.Fatalf("delete = %d body=%s", deleted.Code, deleted.Body.String())
	}
}

func TestNotificationTestSend(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, _ := newM2Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	sender := &fakeNotifySender{}
	srv.notifySender = sender
	h := srv.Handler()
	ch := model.NotificationChannel{
		ID: uuid.New(), SpaceID: spaceID, Kind: model.NotifyKindDingTalk, Name: "钉钉群",
		Target: "https://oapi.dingtalk.com/robot/send?access_token=abc", Enabled: true,
		Events: []string{model.NotifyEventBuildSucceeded},
	}
	st.notifications[ch.ID] = ch

	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/notifications/"+ch.ID.String()+"/test", map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("test send = %d body=%s", rec.Code, rec.Body.String())
	}
	msgs := sender.calls()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Title, "通知测试") {
		t.Fatalf("msgs = %+v", msgs)
	}
	if st.notifications[ch.ID].LastStatus != model.NotifyStatusSuccess {
		t.Fatalf("last status = %s", st.notifications[ch.ID].LastStatus)
	}
}

func TestDispatchNotificationOnBuildAndDeploy(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	sender := &fakeNotifySender{}
	srv.notifySender = sender
	h := srv.Handler()
	for _, event := range []string{model.NotifyEventBuildSucceeded, model.NotifyEventDeploySucceeded} {
		st.notifications[uuid.New()] = model.NotificationChannel{
			ID: uuid.New(), SpaceID: spaceID, ProjectID: &seeded.project.ID,
			Kind: model.NotifyKindFeishu, Name: event, Target: "https://example.com/hook",
			Enabled: true, Events: []string{event},
		}
	}

	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	deployment := deployPlan(t, h, token, plan.PlanHash)
	if deployment.Status != model.DeploySucceeded {
		t.Fatalf("deployment = %s", deployment.Status)
	}
	msgs := sender.waitFor(t, 1)
	if len(msgs) == 0 {
		t.Fatal("部署成功应触发通知")
	}
	if !strings.Contains(msgs[0].Text(), "revision") {
		t.Fatalf("通知正文 = %s", msgs[0].Text())
	}
}

func TestDispatchNotificationSkipsUnsubscribed(t *testing.T) {
	st := newM2Store()
	srv, _, spaceID, seeded := newM2Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	sender := &fakeNotifySender{}
	srv.notifySender = sender
	// 只订阅发布失败，构建成功不应触发。
	st.notifications[uuid.New()] = model.NotificationChannel{
		ID: uuid.New(), SpaceID: spaceID, Kind: model.NotifyKindFeishu, Name: "only-fail",
		Target: "https://example.com/hook", Enabled: true, Events: []string{model.NotifyEventDeployFailed},
	}
	srv.dispatchNotification(spaceID, seeded.project.ID, model.NotifyEventBuildSucceeded, notify.Message{Title: "构建成功"})
	time.Sleep(200 * time.Millisecond)
	if got := sender.calls(); len(got) != 0 {
		t.Fatalf("未订阅事件不应发送: %+v", got)
	}
}
