package store_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/store"
)

// Two uses checked against one stored count cannot both win. The count starts
// above 0 and moves, which is when it decides anything.
func TestUsePasskeyOnce(t *testing.T) {
	stepUpBackends(t, func(t *testing.T, s *store.Store) {
		u, session, _ := stepUpUser(t, s, "passkey@example.com")
		if err := s.SetTOTPSecret(u.ID, "JBSWY3DPEHPK3PXP"); err != nil {
			t.Fatal(err)
		}
		if err := s.EnableTOTP(u.ID, "JBSWY3DPEHPK3PXP", ""); err != nil {
			t.Fatal(err)
		}
		p, err := s.AddPasskey(store.Passkey{
			UserID: u.ID, RPID: "pad.example.com", CredentialID: "Y3JlZA", PublicKey: "a2V5",
			SignCount: 7, Transports: `["internal"]`, Name: "Laptop",
		}, session.ID, u.CredentialEpoch)
		if err != nil {
			t.Fatal(err)
		}
		var won atomic.Int32
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				ok, err := s.UsePasskey(p.ID, u.ID, 7, 8, false)
				if err != nil {
					t.Error(err)
				}
				if ok {
					won.Add(1)
				}
			})
		}
		wg.Wait()
		if won.Load() != 1 {
			t.Errorf("%d uses won, want 1", won.Load())
		}
		got, err := s.UsablePasskeys(u.ID, "pad.example.com")
		if err != nil || len(got) != 1 || got[0].SignCount != 8 || got[0].LastUsedAt == nil {
			t.Errorf("stored passkey: %+v %v", got, err)
		}
	})
}
