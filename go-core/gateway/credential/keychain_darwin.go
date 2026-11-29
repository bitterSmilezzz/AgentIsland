//go:build darwin && cgo

package credential

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>

// macOS file-based keychains support command-line tools and Access Control
// lists. Limit the query to the user-domain default keychain and forbid UI.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
static OSStatus gateway_read_password(const char *service, const char *account, CFTypeRef *result) {
    SecKeychainRef keychain = NULL;
    OSStatus status = SecKeychainCopyDomainDefault(kSecPreferencesDomainUser, &keychain);
    if (status != errSecSuccess) return status;

    CFStringRef serviceRef = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
    CFStringRef accountRef = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
    const void *search[] = {keychain};
    CFArrayRef searchList = CFArrayCreate(NULL, search, 1, &kCFTypeArrayCallBacks);
    status = errSecAllocate;
    if (serviceRef && accountRef && searchList) {
        const void *keys[] = {kSecClass, kSecAttrService, kSecAttrAccount,
            kSecMatchSearchList, kSecMatchLimit, kSecReturnData, kSecUseAuthenticationUI};
        const void *values[] = {kSecClassGenericPassword, serviceRef, accountRef,
            searchList, kSecMatchLimitOne, kCFBooleanTrue, kSecUseAuthenticationUIFail};
        CFDictionaryRef query = CFDictionaryCreate(NULL, keys, values, 7,
            &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
        if (query) {
            status = SecItemCopyMatching(query, result);
            CFRelease(query);
        }
    }
    if (searchList) CFRelease(searchList);
    if (accountRef) CFRelease(accountRef);
    if (serviceRef) CFRelease(serviceRef);
    CFRelease(keychain);
    return status;
}
#pragma clang diagnostic pop
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"
)

func readKeychain(account string) (string, error) {
	service, name := C.CString(keychainService), C.CString(account)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(name))
	var result C.CFTypeRef
	status := C.gateway_read_password(service, name, &result)
	if result != 0 {
		defer C.CFRelease(result)
	}
	if status != C.errSecSuccess {
		return "", fmt.Errorf("upstream Keychain credential unavailable (OSStatus %d)", status)
	}
	if result == 0 || C.CFGetTypeID(result) != C.CFDataGetTypeID() {
		return "", errors.New("invalid upstream Keychain result")
	}
	data := C.CFDataRef(result)
	length := C.CFDataGetLength(data)
	if length <= 0 || length > 16<<10 {
		return "", errors.New("invalid upstream Keychain credential length")
	}
	return C.GoStringN((*C.char)(unsafe.Pointer(C.CFDataGetBytePtr(data))), C.int(length)), nil
}
