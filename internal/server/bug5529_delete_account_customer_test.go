package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-5529: a Stripe customer linked between the billing cancel and the
// deletion's transaction is canceled before the account is deleted.

func requireDeleteAccountUser(t *testing.T, srv *Server, userID string, want bool) {
	t.Helper()
	u, err := srv.store.GetUser(userID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if got := u != nil; got != want {
		t.Fatalf("user exists = %v, want %v", got, want)
	}
}

func TestDeleteAccount_CancelsACustomerLinkedDuringTheDeletion(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	userID, token := bootstrapAccountDeleteUser(t, srv, "")

	var canceled []string
	fake := &fakeSidecar{}
	fake.hook = func(customerID string) {
		canceled = append(canceled, customerID)
		if len(canceled) > 1 {
			return
		}
		if _, err := srv.store.SetUserStripeCustomerIDIfUnset(userID, "cus_late"); err != nil {
			t.Errorf("link the late customer: %v", err)
		}
	}
	srv.SetCloudSidecar(fake)

	rr := deleteAccountReq(srv, map[string]any{"password": "correct-horse-battery-staple"}, token)
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d (%s), want 200", rr.Code, rr.Body.String())
	}
	if want := []string{"", "cus_late"}; !slices.Equal(canceled, want) {
		t.Fatalf("canceled customers %q, want %q", canceled, want)
	}
	requireDeleteAccountUser(t, srv, userID, false)
}

func TestDeleteAccount_KeepsTheAccountWhenTheRepeatCancelFails(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	userID, token := bootstrapAccountDeleteUser(t, srv, "")
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Owned", Slug: "owned-5529", OwnerID: userID})
	if err != nil {
		t.Fatal(err)
	}

	var canceled []string
	fake := &fakeSidecar{}
	fake.hook = func(customerID string) {
		canceled = append(canceled, customerID)
		if len(canceled) > 1 {
			fake.err = errors.New("connect: connection refused")
			return
		}
		if _, err := srv.store.SetUserStripeCustomerIDIfUnset(userID, "cus_late"); err != nil {
			t.Errorf("link the late customer: %v", err)
		}
	}
	srv.SetCloudSidecar(fake)

	rr := deleteAccountReq(srv, map[string]any{"password": "correct-horse-battery-staple"}, token)
	if rr.Code != http.StatusInternalServerError || !strings.Contains(rr.Body.String(), "billing_cancel_failed") {
		t.Fatalf("status %d (%s), want 500 billing_cancel_failed", rr.Code, rr.Body.String())
	}
	if want := []string{"", "cus_late"}; !slices.Equal(canceled, want) {
		t.Fatalf("canceled customers %q, want %q", canceled, want)
	}
	requireDeleteAccountUser(t, srv, userID, true)
	if !liveWorkspace(t, srv, ws.ID) {
		t.Fatal("the owned workspace was deleted")
	}
}

func TestDeleteAccount_StopsWhenTheCustomerKeepsChanging(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	userID, token := bootstrapAccountDeleteUser(t, srv, "")

	var canceled []string
	fake := &fakeSidecar{}
	fake.hook = func(customerID string) {
		canceled = append(canceled, customerID)
		if err := srv.store.SetUserStripeCustomerID(userID, fmt.Sprintf("cus_%d", len(canceled))); err != nil {
			t.Errorf("replace the customer: %v", err)
		}
	}
	srv.SetCloudSidecar(fake)

	rr := deleteAccountReq(srv, map[string]any{"password": "correct-horse-battery-staple"}, token)
	requireBusy503(t, rr, "Billing was already canceled; try again to finish deleting your account")
	if want := []string{"", "cus_1", "cus_2"}; !slices.Equal(canceled, want) {
		t.Fatalf("canceled customers %q, want %q", canceled, want)
	}
	requireDeleteAccountUser(t, srv, userID, true)
}
