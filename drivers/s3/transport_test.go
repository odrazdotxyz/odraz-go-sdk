package s3

import (
	"syscall"
	"testing"

	"github.com/odrazdotxyz/odraz-go-sdk/accounts"
)

// A proxy would be dialled in the endpoint's place, so a caller that restricts
// dialling gets none.
func TestDialControlIgnoresTheEnvironmentProxy(t *testing.T) {
	if newTransport(&accounts.Env{}).Proxy == nil {
		t.Error("without a control the environment's proxy applies")
	}
	env := &accounts.Env{DialControl: func(string, string, syscall.RawConn) error { return nil }}
	if newTransport(env).Proxy != nil {
		t.Error("with a control there must be no proxy")
	}
}
