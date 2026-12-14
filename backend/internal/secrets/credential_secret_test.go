package secrets

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/smithy-go"
)

type fakeCredentialGetter struct {
	values []string
	err    error
	calls  []string
}

func (f *fakeCredentialGetter) GetSecretValue(_ context.Context, secretID string) (string, error) {
	f.calls = append(f.calls, secretID)
	if f.err != nil {
		return "", f.err
	}
	value := f.values[0]
	if len(f.values) > 1 {
		f.values = f.values[1:]
	}
	return value, nil
}

func newTestResolver(getter *fakeCredentialGetter, regions *[]string) (*CredentialSecretResolver, *time.Time) {
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	r := newCredentialSecretResolver("ap-northeast-1", time.Minute, func(_ context.Context, region string) (SecretGetter, error) {
		if regions != nil {
			*regions = append(*regions, region)
		}
		return getter, nil
	})
	r.now = func() time.Time { return now }
	return r, &now
}

func TestCredentialSecretResolverCachesUntilTTLSoRotationTakesEffect(t *testing.T) {
	// 密碼每 7 天輪替：TTL 內重用避免每次查詢都打 AWS，過期後要重讀才拿得到新密碼。
	getter := &fakeCredentialGetter{values: []string{`{"username":"db_readonly_prod","password":"old"}`, `{"username":"db_readonly_prod","password":"new"}`}}
	r, now := newTestResolver(getter, nil)

	first, err := r.Resolve(context.Background(), "example/db/readonly")
	if err != nil || first.Password != "old" {
		t.Fatalf("first resolve = %+v, %v", first, err)
	}
	*now = now.Add(30 * time.Second)
	if cached, _ := r.Resolve(context.Background(), "example/db/readonly"); cached.Password != "old" || len(getter.calls) != 1 {
		t.Fatalf("within TTL should reuse cache without calling AWS: %+v, calls=%d", cached, len(getter.calls))
	}
	*now = now.Add(31 * time.Second)
	if rotated, _ := r.Resolve(context.Background(), "example/db/readonly"); rotated.Password != "new" {
		t.Fatalf("after TTL should read the rotated password, got %+v", rotated)
	}
}

func TestCredentialSecretResolverFetchBypassesCache(t *testing.T) {
	// 儲存與「讀取測試」要確認 secret 現在讀得到，不能拿快取裡的舊結果。
	getter := &fakeCredentialGetter{values: []string{`{"username":"u","password":"a"}`, `{"username":"u","password":"b"}`}}
	r, _ := newTestResolver(getter, nil)
	_, _ = r.Resolve(context.Background(), "s")
	got, err := r.Fetch(context.Background(), "s")
	if err != nil || got.Password != "b" || len(getter.calls) != 2 {
		t.Fatalf("fetch = %+v, %v, calls=%d", got, err, len(getter.calls))
	}
}

func TestCredentialSecretResolverReadsARNInItsOwnRegion(t *testing.T) {
	// 填 ARN 時要到 ARN 所在的 region 讀，填名稱時用預設 region；讀錯 region 會變成「找不到」。
	getter := &fakeCredentialGetter{values: []string{`{"username":"u","password":"p"}`}}
	var regions []string
	r, _ := newTestResolver(getter, &regions)
	_, _ = r.Fetch(context.Background(), "arn:aws:secretsmanager:ap-southeast-1:123456789012:secret:/x/default-AbC123")
	_, _ = r.Fetch(context.Background(), "example/db/readonly")
	if len(regions) != 2 || regions[0] != "ap-southeast-1" || regions[1] != "ap-northeast-1" {
		t.Fatalf("regions = %v, want [ap-southeast-1 ap-northeast-1]", regions)
	}
}

func TestCredentialSecretResolverRejectsSecretsWithoutUsernameOrPassword(t *testing.T) {
	// 格式不對時要明確報錯，不能帶著空帳號或空密碼去連資料庫。
	for _, value := range []string{`not json`, `{"password":"p"}`, `{"username":"u"}`, `{"username":" ","password":"p"}`} {
		r, _ := newTestResolver(&fakeCredentialGetter{values: []string{value}}, nil)
		if _, err := r.Fetch(context.Background(), "s"); !errors.Is(err, ErrCredentialSecretInvalid) {
			t.Fatalf("value %q: err = %v, want ErrCredentialSecretInvalid", value, err)
		}
	}
}

func TestCredentialSecretResolverClassifiesAWSErrors(t *testing.T) {
	// 畫面要能分辨「secret 不存在」與「沒有權限」，兩者的處理方式不同（改名稱 vs. 開 IAM）。
	cases := map[string]error{
		"ResourceNotFoundException": ErrCredentialSecretNotFound,
		"AccessDeniedException":     ErrCredentialSecretAccessDenied,
	}
	for code, want := range cases {
		getter := &fakeCredentialGetter{err: &smithy.GenericAPIError{Code: code, Message: "x"}}
		r, _ := newTestResolver(getter, nil)
		if _, err := r.Fetch(context.Background(), "s"); !errors.Is(err, want) {
			t.Fatalf("%s: err = %v, want %v", code, err, want)
		}
	}
}
