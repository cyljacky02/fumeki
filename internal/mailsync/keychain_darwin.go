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

import "unsafe"

func protectedCacheSupported() bool { return true }

func protectedCacheRead(account string) ([]byte, error) {
	key := C.CString(account)
	defer C.free(unsafe.Pointer(key))
	var data C.CFDataRef
	switch C.fumeki_read(key, &data) {
	case C.errSecSuccess:
		defer C.CFRelease(C.CFTypeRef(data))
		size := C.CFDataGetLength(data)
		if size <= 0 || size > 1<<20 {
			return nil, &Failure{Kind: FailureKeychain}
		}
		return C.GoBytes(unsafe.Pointer(C.CFDataGetBytePtr(data)), C.int(size)), nil
	case C.errSecItemNotFound:
		return nil, &Failure{Kind: FailureReauth}
	default:
		return nil, &Failure{Kind: FailureKeychain}
	}
}

func protectedCacheWrite(account string, value []byte) error {
	key := C.CString(account)
	defer C.free(unsafe.Pointer(key))
	if len(value) == 0 || C.fumeki_write(key, (*C.UInt8)(unsafe.Pointer(&value[0])), C.CFIndex(len(value))) != C.errSecSuccess {
		return &Failure{Kind: FailureKeychain}
	}
	return nil
}
