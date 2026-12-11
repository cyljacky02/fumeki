//go:build windows

package mailsync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

var encodedOutlookScript = encodeUTF16LEBase64(outlookCOMScript)

func encodeUTF16LEBase64(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[i*2:], v)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func runOutlookCOM(ctx context.Context, req outlookRequest) ([]byte, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, &Failure{Kind: FailureInvalid}
	}
	psPath := findWindowsPowerShell()
	if psPath == "" {
		return nil, &Failure{Kind: FailureUnavailable, Detail: "Windows PowerShell (powershell.exe) not found"}
	}
	callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(callCtx, psPath, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodedOutlookScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return nil, &Failure{Kind: FailureUnavailable, Detail: "Classic Outlook COM timed out; check whether Classic Outlook is open and responsive"}
		}
		// If the script emitted a structured JSON failure before exiting, prefer that.
		if trimmed := bytes.TrimSpace(stdout.Bytes()); len(trimmed) > 0 && trimmed[0] == '{' {
			return trimmed, nil
		}
		return nil, &Failure{Kind: FailureUnavailable, Detail: "Classic Outlook COM unavailable; ensure Classic Outlook is open and signed in"}
	}
	out := bytes.TrimSpace(stdout.Bytes())
	if len(out) == 0 || len(out) > maxGraphResponse {
		return nil, &Failure{Kind: FailureInvalid, Detail: "Classic Outlook returned an empty or oversized response"}
	}
	return out, nil
}

func findWindowsPowerShell() string {
	if sysDir, err := windows.GetSystemDirectory(); err == nil && sysDir != "" {
		candidate := filepath.Join(sysDir, "WindowsPowerShell", "v1.0", "powershell.exe")
		if p, err := exec.LookPath(candidate); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("powershell.exe"); err == nil && strings.EqualFold(filepath.Ext(p), ".exe") {
		return p
	}
	return ""
}
