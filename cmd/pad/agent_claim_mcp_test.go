package main

import (
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/mcp"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func TestAgentClaim_UnverifiedKeptTokenMCPWriteRefused(t *testing.T) {
	f := newCapFixture(t, cfgHTTP, true, nil, "true")
	until := time.Now().UTC().Add(7 * 24 * time.Hour)
	prov, err := f.store.CreateUnclaimedUser("Test Agent", until)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := f.store.CreateWorkspace(models.WorkspaceCreate{Name: "Agent space", OwnerID: prov.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.AddWorkspaceMember(ws.ID, prov.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SeedCollectionsFromTemplate(ws.ID, "startup"); err != nil {
		t.Fatal(err)
	}
	tok, err := f.store.CreateAPIToken(prov.ID, models.APITokenCreate{Name: "Agent signup", WorkspaceID: ws.ID}, 0, 0, store.WithTokenExpiresAt(until))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.InsertAgentSignup(store.AgentSignup{
		UserID:         prov.ID,
		WorkspaceID:    ws.ID,
		AgentName:      "Test Agent",
		Template:       "startup",
		ClaimTokenHash: "mcp-claim-tok-hash",
		ClaimCodeHash:  "mcp-claim-code-hash",
		CreatedAt:      time.Now().UTC(),
		ExpiresAt:      until,
	}); err != nil {
		t.Fatal(err)
	}
	unverified := bug3864User(t, f, "unverified-claimer@example.com", true)
	if _, err := f.store.ClaimAgentSignup(store.AgentClaimInput{
		SecretHash:   "mcp-claim-tok-hash",
		ClaimerID:    unverified.ID,
		ClaimerEpoch: unverified.CredentialEpoch,
		Keep:         true,
	}); err != nil {
		t.Fatalf("ClaimAgentSignup: %v", err)
	}
	f.ws = ws
	remote := bug3864Remote(t, f, tok.Token, bug3864Create)
	want := bug3864Want{mcp.ErrorCode("email_not_verified"), "", bug3864HintEmail}
	bug3864Check(t, remote, want)
	if n := bug3864CountTitled(t, f); n != 0 {
		t.Fatalf("refused MCP write created %d items", n)
	}
	u, err := f.store.GetUser(unverified.ID)
	if err != nil || u == nil || u.IsEmailVerified() {
		t.Fatalf("claimer email verification changed: %+v %v", u, err)
	}
}
