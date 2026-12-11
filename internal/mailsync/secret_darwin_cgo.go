//go:build darwin && cgo

package mailsync

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>

static CFMutableDictionaryRef fumeki_query(const char *account) {
    CFMutableDictionaryRef query = CFDictionaryCreateMutable(NULL, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    CFStringRef name = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
    CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
    CFDictionarySetValue(query, kSecAttrService, CFSTR("com.fumeki.graph.oauth"));
    CFDictionarySetValue(query, kSecAttrAccount, name);
    CFDictionarySetValue(query, kSecAttrSynchronizable, kCFBooleanFalse);
    CFRelease(name);
    return query;
}

static OSStatus fumeki_read(const char *account, CFDataRef *data) {
    CFMutableDictionaryRef query = fumeki_query(account);
    CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
    CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);
    OSStatus status = SecItemCopyMatching(query, (CFTypeRef *)data);
    CFRelease(query);
    return status;
}

static OSStatus fumeki_write(const char *account, const UInt8 *value, CFIndex length) {
    CFMutableDictionaryRef query = fumeki_query(account);
    CFDataRef data = CFDataCreate(NULL, value, length);
    CFDictionarySetValue(query, kSecValueData, data);
    OSStatus status = SecItemAdd(query, NULL);
    if (status == errSecDuplicateItem) {
        CFDictionaryRemoveValue(query, kSecValueData);
        const void *keys[] = { kSecValueData };
        const void *values[] = { data };
        CFDictionaryRef fields = CFDictionaryCreate(NULL, keys, values, 1,
            &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
        status = SecItemUpdate(query, fields);
        CFRelease(fields);
    }
    CFRelease(data);
    CFRelease(query);
    return status;
}
*/
import "C"

import (
	"context"
	"unsafe"

	"github.com/cyljacky02/fumeki/internal/store"
)

type darwinKeychainStore struct{}

func platformDefaultSecretStore(*store.DB) SecretStore { return darwinKeychainStore{} }

func (darwinKeychainStore) Backend() string { return "darwin-keychain" }

func (darwinKeychainStore) Check(ctx context.Context) error { return ctx.Err() }

func (darwinKeychainStore) Load(ctx context.Context, account string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := C.CString(account)
	defer C.free(unsafe.Pointer(key))
	var data C.CFDataRef
	switch C.fumeki_read(key, &data) {
	case C.errSecSuccess:
		defer C.CFRelease(C.CFTypeRef(data))
		size := C.CFDataGetLength(data)
		if size <= 0 || size > 1<<20 {
			return nil, &Failure{Kind: FailureKeychain, Detail: "macOS Keychain returned an invalid credential size"}
		}
		return C.GoBytes(unsafe.Pointer(C.CFDataGetBytePtr(data)), C.int(size)), nil
	case C.errSecItemNotFound:
		return nil, ErrSecretNotFound
	default:
		return nil, &Failure{Kind: FailureKeychain, Detail: "macOS Keychain read failed"}
	}
}

func (darwinKeychainStore) Save(ctx context.Context, account string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := C.CString(account)
	defer C.free(unsafe.Pointer(key))
	if len(value) == 0 || C.fumeki_write(key, (*C.UInt8)(unsafe.Pointer(&value[0])), C.CFIndex(len(value))) != C.errSecSuccess {
		return &Failure{Kind: FailureKeychain, Detail: "macOS Keychain write failed"}
	}
	return nil
}
