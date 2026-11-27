package s3_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/odrazdotxyz/odraz-go-sdk/accounts"
	"github.com/odrazdotxyz/odraz-go-sdk/drivers/s3"
	"github.com/odrazdotxyz/odraz-go-sdk/files"
)

var errBlocked = errors.New("address refused by the caller")

// emptyBucket answers every listing with nothing and closes the connection.
func emptyBucket(t *testing.T) (*httptest.Server, *atomic.Int64) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Name>b</Name><KeyCount>0</KeyCount><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	srv.Config.SetKeepAlivesEnabled(false)
	t.Cleanup(srv.Close)
	return srv, &requests
}

func dialAccount(t *testing.T, endpoint string) (accounts.Account, accounts.SecretStore) {
	t.Helper()
	store := accounts.NewMemoryStore()
	acc, err := accounts.Configure(context.Background(), store, accounts.Account{ID: "dial", Adapter: s3.Name}, "access-key",
		map[string]string{"endpoint": endpoint, "bucket": "bucket", "username": "key", "password": "secret"})
	if err != nil {
		t.Fatal(err)
	}
	return acc, store
}

func TestDialControlRefusesTheEndpoint(t *testing.T) {
	srv, requests := emptyBucket(t)
	acc, store := dialAccount(t, srv.URL)
	refuse := accounts.WithDialControl(func(string, string, syscall.RawConn) error { return errBlocked })
	if err := accounts.Validate(context.Background(), acc, store, refuse); !errors.Is(err, errBlocked) {
		t.Errorf("got %v", err)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests reached the server", n)
	}
}

func TestDialControlCoversEveryOperation(t *testing.T) {
	srv, _ := emptyBucket(t)
	acc, store := dialAccount(t, srv.URL)
	var dials atomic.Int64
	once := accounts.WithDialControl(func(string, string, syscall.RawConn) error {
		if dials.Add(1) > 1 {
			return errBlocked
		}
		return nil
	})
	ctx := context.Background()
	h, err := accounts.Open(ctx, acc, store, once)
	if err != nil {
		t.Fatal(err)
	}
	client, err := files.ForAccount(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	drive, err := client.OpenDrive(ctx, s3.DriveID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := drive.List(ctx, "/"); err != nil {
		t.Fatalf("the allowed dial: %v", err)
	}
	err = drive.Write(ctx, "/a.txt", strings.NewReader("a"), files.WriteOptions{Size: 1})
	if !errors.Is(err, errBlocked) {
		t.Errorf("a later write: %v", err)
	}
}

func TestDialControlSeesTheResolvedAddress(t *testing.T) {
	srv, _ := emptyBucket(t)
	acc, store := dialAccount(t, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1))
	var mu sync.Mutex
	var seen []string
	watch := accounts.WithDialControl(func(_, address string, _ syscall.RawConn) error {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, address)
		return nil
	})
	if err := accounts.Validate(context.Background(), acc, store, watch); err != nil {
		t.Fatal(err)
	}
	if len(seen) == 0 {
		t.Fatal("the control was not asked")
	}
	for _, a := range seen {
		if _, err := netip.ParseAddrPort(a); err != nil {
			t.Errorf("not a literal address: %q", a)
		}
	}
}
