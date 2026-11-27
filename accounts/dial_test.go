package accounts_test

import (
	"context"
	"errors"
	"syscall"
	"testing"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/accounts"
)

func TestDialControlNeedsAnAdapterThatHonoursIt(t *testing.T) {
	accounts.Register(accounts.Adapter{Name: "dial-ignored-test"})
	var got *accounts.Env
	accounts.Register(accounts.Adapter{Name: "dial-honoured-test", HonoursDialControl: true,
		Validate: func(_ context.Context, env *accounts.Env) error { got = env; return nil }})
	ctx := context.Background()
	control := accounts.WithDialControl(func(string, string, syscall.RawConn) error { return nil })

	ignored := accounts.Account{ID: "a", Adapter: "dial-ignored-test"}
	if _, err := accounts.Open(ctx, ignored, nil, control); !errors.Is(err, odraz.ErrUnsupported) {
		t.Errorf("open: %v", err)
	}
	if err := accounts.Validate(ctx, ignored, nil, control); !errors.Is(err, odraz.ErrUnsupported) {
		t.Errorf("validate: %v", err)
	}
	if _, err := accounts.Open(ctx, ignored, nil); err != nil {
		t.Errorf("without the option: %v", err)
	}
	if err := accounts.Validate(ctx, accounts.Account{ID: "b", Adapter: "dial-honoured-test"}, nil, control); err != nil || got == nil || got.DialControl == nil {
		t.Errorf("honoured: %v %+v", err, got)
	}
}
