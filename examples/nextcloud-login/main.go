// Command nextcloud-login logs in to a Nextcloud server with its browser login (Login Flow v2), then lists the
// drives with the app password it receives. Use it to check a real server.
//
//	go run ./examples/nextcloud-login -server https://cloud.example.org [-insecure]
//
// It prints an address: open it in a browser, sign in and press "Grant access". The app password then appears in
// your Security settings as "odraz-go-sdk example", where you can revoke it.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/odrazdotxyz/odraz-go-sdk/accounts"
	"github.com/odrazdotxyz/odraz-go-sdk/files"
	"github.com/odrazdotxyz/odraz-go-sdk/vendors/nextcloud"
)

func main() {
	server := flag.String("server", "", "Nextcloud server URL")
	insecure := flag.Bool("insecure", false, "skip TLS certificate verification (self-signed servers)")
	flag.Parse()
	if *server == "" {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	if err := run(ctx, *server, *insecure); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, server string, insecure bool) error {
	var hc *http.Client
	if insecure {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // an example for self-signed test servers
		hc = &http.Client{Timeout: 30 * time.Second, Transport: tr}
	}
	flow, err := nextcloud.BeginLogin(ctx, hc, server, "odraz-go-sdk example")
	if err != nil {
		return err
	}
	fmt.Println("Open this address in your browser, sign in and grant access:\n\n  " + flow.LoginURL + "\n")
	res, err := flow.Wait(ctx, time.Second)
	if err != nil {
		return err
	}
	fmt.Printf("signed in as %s\n", res.LoginName)

	store := accounts.NewMemoryStore() // a real app uses its keychain
	acc, err := accounts.Configure(ctx, store, accounts.Account{ID: "demo", Label: "demo", Adapter: nextcloud.Name}, "app-password",
		map[string]string{"url": res.Server, accounts.SecretUsername: res.LoginName, accounts.SecretPassword: res.AppPassword})
	if err != nil {
		return err
	}
	if insecure {
		acc.Config[accounts.ConfigInsecure] = "true"
	}
	if err := accounts.Validate(ctx, acc, store); err != nil {
		return fmt.Errorf("the new app password does not work: %w", err)
	}
	h, err := accounts.Open(ctx, acc, store)
	if err != nil {
		return err
	}
	cl, err := files.ForAccount(ctx, h)
	if err != nil {
		return err
	}
	drives, err := cl.Drives(ctx)
	if err != nil {
		return err
	}
	for _, d := range drives {
		fmt.Printf("drive %s (%s)\n", d.Name, d.Kind)
	}
	return nil
}
