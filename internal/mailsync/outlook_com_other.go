//go:build !windows

package mailsync

import "context"

func runOutlookCOM(context.Context, outlookRequest) ([]byte, error) {
	return nil, &Failure{
		Kind:   FailureUnavailable,
		Detail: "Classic Outlook COM source is available only on Windows",
	}
}
