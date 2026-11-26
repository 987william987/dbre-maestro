package notification

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSendToRecipientUsesOpenID(t *testing.T) {
	t.Helper()

	var seenMessageRequest bool

	client := NewClient(Config{
		Mode:      ModeApp,
		AppID:     "cli_test",
		AppSecret: "secret_test",
	})
	client.http = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.String() == "https://open.larksuite.com/open-apis/auth/v3/tenant_access_token/internal":
				return jsonResponse(http.StatusOK, `{"code":0,"tenant_access_token":"tenant-token","expire":7200}`), nil
			case strings.HasPrefix(req.URL.String(), "https://open.larksuite.com/open-apis/im/v1/messages"):
				seenMessageRequest = true
				if got := req.URL.Query().Get("receive_id_type"); got != "open_id" {
					t.Fatalf("receive_id_type = %q, want open_id", got)
				}
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatalf("read request body: %v", err)
				}
				payload := string(body)
				if !strings.Contains(payload, `"receive_id":"ou_test_recipient"`) {
					t.Fatalf("receive_id payload mismatch: %s", payload)
				}
				return jsonResponse(http.StatusOK, `{"code":0,"msg":"success","data":{"message_id":"om_review_1"}}`), nil
			default:
				t.Fatalf("unexpected request: %s", req.URL.String())
				return nil, nil
			}
		}),
	}

	result := client.SendToRecipient(context.Background(), "ou_test_recipient", Message{Title: "ticket", Body: "hello"})
	if result.Err != nil {
		t.Fatalf("expected success, got error: %v", result.Err)
	}
	if result.Attempts != 1 {
		t.Fatalf("Attempts = %d, want 1", result.Attempts)
	}
	if result.MessageID != "om_review_1" {
		t.Fatalf("MessageID = %q, want om_review_1", result.MessageID)
	}
	if !seenMessageRequest {
		t.Fatal("expected message request to be sent")
	}
}

func TestUpdateMessagePatchesExistingInteractiveCard(t *testing.T) {
	client := NewClient(Config{Mode: ModeApp, AppID: "cli_test", AppSecret: "secret_test"})
	client.http = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://open.larksuite.com/open-apis/auth/v3/tenant_access_token/internal":
			return jsonResponse(http.StatusOK, `{"code":0,"tenant_access_token":"tenant-token","expire":7200}`), nil
		case "https://open.larksuite.com/open-apis/im/v1/messages/om_review_1":
			if req.Method != http.MethodPatch {
				t.Fatalf("method = %s, want PATCH", req.Method)
			}
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), `\"content\":`) || !strings.Contains(string(body), `工單已完成`) {
				t.Fatalf("unexpected update payload: %s", body)
			}
			return jsonResponse(http.StatusOK, `{"code":0,"msg":"success"}`), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL.String())
			return nil, nil
		}
	})}
	result := client.UpdateMessage(context.Background(), "om_review_1", Card{Title: "工單已完成"})
	if result.Err != nil || result.Attempts != 1 {
		t.Fatalf("UpdateMessage() = %#v", result)
	}
}

func TestSendToRecipientTypeUsesUnionID(t *testing.T) {
	var seenMessageRequest bool

	client := NewClient(Config{
		Mode:      ModeApp,
		AppID:     "cli_test",
		AppSecret: "secret_test",
	})
	client.http = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.String() == "https://open.larksuite.com/open-apis/auth/v3/tenant_access_token/internal":
				return jsonResponse(http.StatusOK, `{"code":0,"tenant_access_token":"tenant-token","expire":7200}`), nil
			case strings.HasPrefix(req.URL.String(), "https://open.larksuite.com/open-apis/im/v1/messages"):
				seenMessageRequest = true
				if got := req.URL.Query().Get("receive_id_type"); got != "union_id" {
					t.Fatalf("receive_id_type = %q, want union_id", got)
				}
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatalf("read request body: %v", err)
				}
				payload := string(body)
				if !strings.Contains(payload, `"receive_id":"on_test_recipient"`) {
					t.Fatalf("receive_id payload mismatch: %s", payload)
				}
				return jsonResponse(http.StatusOK, `{"code":0,"msg":"success"}`), nil
			default:
				t.Fatalf("unexpected request: %s", req.URL.String())
				return nil, nil
			}
		}),
	}

	result := client.SendToRecipientType(context.Background(), "union_id", "on_test_recipient", Message{Title: "ticket", Body: "hello"})
	if result.Err != nil {
		t.Fatalf("expected success, got error: %v", result.Err)
	}
	if result.Attempts != 1 {
		t.Fatalf("Attempts = %d, want 1", result.Attempts)
	}
	if !seenMessageRequest {
		t.Fatal("expected message request to be sent")
	}
}

func TestSendToRecipientRefreshesInvalidTenantToken(t *testing.T) {
	var tokenRequests int
	var messageRequests int

	client := NewClient(Config{
		Mode:      ModeApp,
		AppID:     "cli_test",
		AppSecret: "secret_test",
	})
	client.http = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.String() == "https://open.larksuite.com/open-apis/auth/v3/tenant_access_token/internal":
				tokenRequests++
				if tokenRequests == 1 {
					return jsonResponse(http.StatusOK, `{"code":0,"tenant_access_token":"stale-token","expire":7200}`), nil
				}
				return jsonResponse(http.StatusOK, `{"code":0,"tenant_access_token":"fresh-token","expire":7200}`), nil
			case strings.HasPrefix(req.URL.String(), "https://open.larksuite.com/open-apis/im/v1/messages"):
				messageRequests++
				if got := req.Header.Get("Authorization"); got == "Bearer stale-token" {
					return jsonResponse(http.StatusOK, `{"code":99991663,"msg":"Invalid access token for authorization. Please make a request with token attached."}`), nil
				}
				if got := req.Header.Get("Authorization"); got != "Bearer fresh-token" {
					t.Fatalf("Authorization = %q, want fresh token", got)
				}
				return jsonResponse(http.StatusOK, `{"code":0,"msg":"success"}`), nil
			default:
				t.Fatalf("unexpected request: %s", req.URL.String())
				return nil, nil
			}
		}),
	}

	result := client.SendToRecipient(context.Background(), "ou_test_recipient", Message{Title: "ticket", Body: "hello"})
	if result.Err != nil {
		t.Fatalf("expected success after token refresh, got error: %v", result.Err)
	}
	if result.Attempts != 2 {
		t.Fatalf("Attempts = %d, want 2", result.Attempts)
	}
	if tokenRequests != 2 {
		t.Fatalf("tokenRequests = %d, want 2", tokenRequests)
	}
	if messageRequests != 2 {
		t.Fatalf("messageRequests = %d, want 2", messageRequests)
	}
}

func TestBuildTextWithTicketNoUsesNewLineLayout(t *testing.T) {
	client := NewClient(Config{Mode: ModeWebhook, WebhookURL: "https://example.invalid"})

	got := client.buildText(Message{
		Title:    "工單待審核",
		TicketNo: "TK-001",
		Body:     "工單類型：DDL\n目前狀態：待審核",
	})

	want := "【工單待審核】工單 TK-001\n工單類型：DDL\n目前狀態：待審核"
	if got != want {
		t.Fatalf("buildText() = %q, want %q", got, want)
	}
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    &http.Request{URL: &url.URL{}},
	}
}

// Slow query digests are built outside this package (card JSON 2.0); the raw
// card must reach the group chat unchanged, or the digest layout breaks.
func TestSendToChatPostsRawCardUnchanged(t *testing.T) {
	rawCard := `{"schema":"2.0","body":{"elements":[{"tag":"markdown","content":"<font color='grey'>x</font>"}]}}`
	client := NewClient(Config{Mode: ModeApp, AppID: "cli_test", AppSecret: "secret_test"})
	client.http = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/tenant_access_token/internal") {
			return jsonResponse(http.StatusOK, `{"code":0,"tenant_access_token":"tenant-token","expire":7200}`), nil
		}
		if got := req.URL.Query().Get("receive_id_type"); got != "chat_id" {
			t.Fatalf("receive_id_type = %q, want chat_id", got)
		}
		var payload struct {
			ReceiveID string `json:"receive_id"`
			MsgType   string `json:"msg_type"`
			Content   string `json:"content"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if payload.ReceiveID != "oc_daily" || payload.MsgType != "interactive" || payload.Content != rawCard {
			t.Fatalf("payload = %+v", payload)
		}
		return jsonResponse(http.StatusOK, `{"code":0,"msg":"success","data":{"message_id":"om_digest"}}`), nil
	})}

	result := client.SendToRecipientType(context.Background(), "chat_id", "oc_daily", Message{RawCard: json.RawMessage(rawCard)})
	if result.Err != nil || result.MessageID != "om_digest" {
		t.Fatalf("result = %+v", result)
	}
}
