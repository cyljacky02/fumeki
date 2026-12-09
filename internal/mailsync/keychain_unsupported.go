//go:build !darwin || !cgo

package mailsync

func protectedCacheSupported() bool { return false }

func protectedCacheRead(string) ([]byte, error) {
	return nil, &Failure{Kind: FailureKeychain}
}

func protectedCacheWrite(string, []byte) error {
	return &Failure{Kind: FailureKeychain}
}
