package nextcloud_test

import (
	"testing"
)

// The login name can differ from the user's id (an e-mail address, say), and
// every user's own files are the drive "personal": the owner tells them apart.
func TestPersonalDriveNamesItsOwner(t *testing.T) {
	srv := fakeNextcloud(t) // the id is "a.li@ce"
	for _, login := range []string{"alice", "alice@example.com"} {
		ds, err := openClient(t, srv.URL, login, "pw").Drives(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			want := ""
			if d.ID == "personal" {
				want = "a.li@ce"
			}
			if d.OwnerID != want {
				t.Errorf("%s: drive %s has owner %q, want %q", login, d.ID, d.OwnerID, want)
			}
		}
	}
}
