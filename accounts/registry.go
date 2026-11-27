package accounts

import (
	"context"
	"fmt"
	"io"
	"sort"
	"sync"
	"syscall"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
)

// Domain names a capability area of an adapter ("files", later "calendar"...).
// Each domain package defines its own constant, so adding a domain never
// touches this package.
type Domain string

// Adapter is what a vendor/driver package registers from init().
type Adapter struct {
	Name        string
	Label       string
	AuthMethods []AuthMethod
	Fields      []Field // connection fields (URL, proxy options...)
	// Domains maps each supported domain to its typed factory (e.g.
	// files.Factory). Values are interpreted by the domain package.
	Domains map[Domain]any
	// Refresh, if set, returns the hook that renews expiring or rejected
	// bearer credentials for an account (OIDC). It may return nil when the
	// account does not use refreshable credentials.
	Refresh func(env *Env) RefreshFunc
	// Validate checks that the account works (reachable, credentials ok) and
	// returns ErrAuth, ErrNotFound or ErrBlockedByProxy with a clear message.
	Validate func(ctx context.Context, env *Env) error
	// Avatar, if set, returns the signed-in user's profile picture: the image, its content type (image/*) and an
	// error. ErrNotFound means the user has none. size is a hint in pixels.
	Avatar func(ctx context.Context, env *Env, size int) (io.ReadCloser, string, error)
	// HonoursDialControl says that every connection the adapter makes goes
	// through Env.DialControl. Open refuses WithDialControl for the others.
	HonoursDialControl bool
}

var (
	regMu    sync.RWMutex
	registry = map[string]Adapter{}
)

// Register adds an adapter. It panics on an empty or duplicate name, like
// database/sql.Register. Call it from init().
func Register(a Adapter) {
	regMu.Lock()
	defer regMu.Unlock()
	if a.Name == "" {
		panic("accounts: Register with empty adapter name")
	}
	if _, dup := registry[a.Name]; dup {
		panic("accounts: Register called twice for adapter " + a.Name)
	}
	registry[a.Name] = a
}

// Lookup returns a registered adapter.
func Lookup(name string) (Adapter, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	a, ok := registry[name]
	return a, ok
}

// Adapters lists registered adapters sorted by name.
func Adapters() []Adapter {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]Adapter, 0, len(registry))
	for _, a := range registry {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Handle is an opened account. Domain packages obtain their client from it,
// e.g. files.ForAccount(ctx, handle).
type Handle struct {
	Account Account
	Env     *Env
	adapter Adapter
}

// Open resolves the adapter and builds its environment (credentials, extra
// headers, client certificate) from the account and the secret store.
func Open(ctx context.Context, acc Account, store SecretStore, opts ...OpenOption) (*Handle, error) {
	a, ok := Lookup(acc.Adapter)
	if !ok {
		return nil, fmt.Errorf("accounts: adapter %q is not registered: %w", acc.Adapter, odraz.ErrUnsupported)
	}
	env, err := newEnv(ctx, acc, store)
	if err != nil {
		return nil, err
	}
	var o openOptions
	for _, f := range opts {
		f(&o)
	}
	if o.dial != nil {
		if !a.HonoursDialControl {
			return nil, fmt.Errorf("accounts: adapter %q cannot restrict what it dials: %w", acc.Adapter, odraz.ErrUnsupported)
		}
		env.DialControl = o.dial
	}
	var refresh RefreshFunc
	if a.Refresh != nil {
		refresh = a.Refresh(env)
	}
	if o.refresh != nil {
		refresh = o.refresh
	}
	if sp, ok := env.Creds.(storeProvider); ok && refresh != nil {
		env.Creds = newRefreshingProvider(sp, refresh)
	}
	return &Handle{Account: acc, Env: env, adapter: a}, nil
}

type openOptions struct {
	refresh RefreshFunc
	dial    DialControl
}

// OpenOption customizes Open.
type OpenOption func(*openOptions)

// WithRefresh overrides the adapter's credential refresh hook.
func WithRefresh(f RefreshFunc) OpenOption { return func(o *openOptions) { o.refresh = f } }

// DialControl is asked before every connection, with the address that is about
// to be dialled (after name resolution), as net.Dialer.Control. An error stops
// the connection and is returned to the caller.
type DialControl func(network, address string, c syscall.RawConn) error

// WithDialControl restricts what an account may connect to, for example to
// keep a server that opens user-given endpoints away from internal addresses.
// The environment's proxy is not used then, as it would be dialled instead of
// the endpoint. Only adapters with HonoursDialControl accept it.
func WithDialControl(f DialControl) OpenOption { return func(o *openOptions) { o.dial = f } }

// Adapter returns the adapter description.
func (h *Handle) Adapter() Adapter { return h.adapter }

// Supports reports whether the adapter implements the domain.
func (h *Handle) Supports(d Domain) bool { _, ok := h.adapter.Domains[d]; return ok }

// DomainFactory returns the raw factory registered for d, or an error
// wrapping odraz.ErrUnsupported. Domain packages type-assert it.
func (h *Handle) DomainFactory(d Domain) (any, error) {
	f, ok := h.adapter.Domains[d]
	if !ok {
		return nil, fmt.Errorf("accounts: adapter %q does not support %s: %w", h.adapter.Name, d, odraz.ErrUnsupported)
	}
	return f, nil
}

// Validate opens the account and runs the adapter's check.
func Validate(ctx context.Context, acc Account, store SecretStore, opts ...OpenOption) error {
	h, err := Open(ctx, acc, store, opts...)
	if err != nil {
		return err
	}
	if h.adapter.Validate == nil {
		return nil
	}
	return h.adapter.Validate(ctx, h.Env)
}

// ErrBadFactory reports an adapter that registered a wrong factory type.
func ErrBadFactory(d Domain, got any) error {
	return fmt.Errorf("accounts: factory for %s has unexpected type %T", d, got)
}

// MaxAvatarSize is the largest size Avatar accepts.
const MaxAvatarSize = 512

// Avatar returns the account user's profile picture (see Adapter.Avatar), about size x size pixels (0 means
// 64). It returns an error matching odraz.ErrUnsupported when the adapter has no avatars and ErrNotFound when
// this user has none: callers then show their own placeholder, such as the vendor's icon. The caller closes
// the body.
func (h *Handle) Avatar(ctx context.Context, size int) (io.ReadCloser, string, error) {
	if h.adapter.Avatar == nil {
		return nil, "", fmt.Errorf("accounts: adapter %q has no avatars: %w", h.adapter.Name, odraz.ErrUnsupported)
	}
	if size == 0 {
		size = 64
	}
	if size < 0 || size > MaxAvatarSize {
		return nil, "", fmt.Errorf("accounts: avatar size %d must be between 1 and %d: %w", size, MaxAvatarSize, odraz.ErrInvalidPath)
	}
	return h.adapter.Avatar(ctx, h.Env, size)
}
