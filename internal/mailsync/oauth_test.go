package mailsync

import (
	"errors"
	"testing"
)

// Microsoft identity platform tokens list every delegated scope already
// consented for the client, not only the requested ones. Extra read-only
// grants must not block sign-in; any write-capable grant must, with its own
// precise blocker.
func TestTokenScopeAdmission(t *testing.T) {
	for _, tc := range []struct {
		scopes []string
		want   FailureKind
	}{
		{[]string{"openid", "profile", "offline_access", "https://graph.microsoft.com/Mail.Read"}, ""},
		{[]string{"Mail.Read", "User.Read", "email", "Calendars.Read", "Mail.ReadBasic", "User.ReadBasic.All", "MailboxSettings.Read", "Mail.Read.Shared", "Files.Read.Selected"}, ""},
		{[]string{"User.Read"}, FailureDenied},
		{[]string{"Mail.Read", "Mail.ReadWrite"}, FailureWriteScope},
		{[]string{"Mail.Read", "Mail.Send"}, FailureWriteScope},
		{[]string{"Mail.Read", "https://graph.microsoft.com/Files.ReadWrite.All"}, FailureWriteScope},
		{[]string{"Mail.Read", "MailboxSettings.ReadWrite"}, FailureWriteScope},
		{[]string{"Mail.Read", "EWS.AccessAsUser.All"}, FailureWriteScope},
		{[]string{"Mail.Read", "https://outlook.office.com/Mail.Read"}, FailureWriteScope},
	} {
		err := admitScopes(tc.scopes)
		var failure *Failure
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%v rejected: %v", tc.scopes, err)
		case tc.want != "" && (!errors.As(err, &failure) || failure.Kind != tc.want):
			t.Errorf("%v = %v, want %s", tc.scopes, err, tc.want)
		}
	}
}
