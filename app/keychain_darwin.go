//go:build darwin && !rmaskdev

package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

static CFDictionaryRef rm_query(CFStringRef svc, CFStringRef acc, int returnData) {
	const void *keys[5] = { kSecClass, kSecAttrService, kSecAttrAccount, kSecReturnData, kSecMatchLimit };
	const void *vals[5] = { kSecClassGenericPassword, svc, acc, kCFBooleanTrue, kSecMatchLimitOne };
	return CFDictionaryCreate(NULL, keys, vals, returnData ? 5 : 3, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
}

// rm_kc_get copies the item's data into a malloc'd buffer the caller frees.
static OSStatus rm_kc_get(const char *service, const char *account, void **out, long *outLen) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFDictionaryRef q = rm_query(svc, acc, 1);
	CFTypeRef result = NULL;
	OSStatus st = SecItemCopyMatching(q, &result);
	CFRelease(q); CFRelease(svc); CFRelease(acc);
	*out = NULL; *outLen = 0;
	if (st == errSecSuccess && result != NULL) {
		CFDataRef d = (CFDataRef)result;
		CFIndex n = CFDataGetLength(d);
		*out = malloc(n);
		memcpy(*out, CFDataGetBytePtr(d), n);
		*outLen = n;
		CFRelease(result);
	}
	return st;
}

static OSStatus rm_kc_add(const char *service, const char *account, const void *data, long len, const char *label) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFStringRef lab = CFStringCreateWithCString(NULL, label, kCFStringEncodingUTF8);
	CFDataRef d = CFDataCreate(NULL, data, len);
	const void *keys[5] = { kSecClass, kSecAttrService, kSecAttrAccount, kSecAttrLabel, kSecValueData };
	const void *vals[5] = { kSecClassGenericPassword, svc, acc, lab, d };
	CFDictionaryRef q = CFDictionaryCreate(NULL, keys, vals, 5, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	OSStatus st = SecItemAdd(q, NULL);
	CFRelease(q); CFRelease(d); CFRelease(lab); CFRelease(svc); CFRelease(acc);
	return st;
}

static OSStatus rm_kc_delete(const char *service, const char *account) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFDictionaryRef q = rm_query(svc, acc, 0);
	OSStatus st = SecItemDelete(q);
	CFRelease(q); CFRelease(svc); CFRelease(acc);
	return st;
}

static char *rm_kc_message(OSStatus st) {
	CFStringRef s = SecCopyErrorMessageString(st, NULL);
	if (s == NULL) return NULL;
	CFIndex n = CFStringGetMaximumSizeForEncoding(CFStringGetLength(s), kCFStringEncodingUTF8) + 1;
	char *buf = malloc(n);
	if (!CFStringGetCString(s, buf, n, kCFStringEncodingUTF8)) { buf[0] = 0; }
	CFRelease(s);
	return buf;
}
*/
import "C"

import (
	"crypto/rand"
	"errors"
	"fmt"
	"unsafe"
)

const (
	keychainService = "dev.rmask.vault"
	keychainAccount = "vault-key-v1"
	keychainLabel   = "Rmask vault key"
	errSecItemNotFound = -25300
	errSecDuplicateItem = -25299
)

var errKeyMissing = errors.New("the vault key is not in the Keychain")

// keychainKey keeps the vault's 32-byte key as a generic password item in the
// user's login Keychain. The key never leaves the process except to the
// Keychain itself.
type keychainKey struct {
	create bool // make a key when there is none
}

func (k keychainKey) Key() ([]byte, error) {
	b, err := kcGet()
	if err == nil {
		if len(b) != 32 {
			return nil, errors.New("the Keychain item for Rmask holds an invalid key")
		}
		return b, nil
	}
	if !errors.Is(err, errKeyMissing) || !k.create {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := kcAdd(key); err != nil {
		if errors.Is(err, errDuplicate) {
			return kcGet()
		}
		return nil, err
	}
	return key, nil
}

var errDuplicate = errors.New("duplicate keychain item")

func kcGet() ([]byte, error) {
	svc, acc := C.CString(keychainService), C.CString(keychainAccount)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	var out unsafe.Pointer
	var n C.long
	st := C.rm_kc_get(svc, acc, &out, &n)
	if st == errSecItemNotFound {
		return nil, errKeyMissing
	}
	if st != 0 {
		return nil, kcError("read the vault key from the Keychain", st)
	}
	defer C.free(out)
	b := C.GoBytes(out, C.int(n))
	// wipe the C copy before freeing it
	C.memset(out, 0, C.size_t(n))
	return b, nil
}

func kcAdd(key []byte) error {
	svc, acc, lab := C.CString(keychainService), C.CString(keychainAccount), C.CString(keychainLabel)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	defer C.free(unsafe.Pointer(lab))
	st := C.rm_kc_add(svc, acc, unsafe.Pointer(&key[0]), C.long(len(key)), lab)
	if st == errSecDuplicateItem {
		return errDuplicate
	}
	if st != 0 {
		return kcError("store the vault key in the Keychain", st)
	}
	return nil
}

func kcDelete() error {
	svc, acc := C.CString(keychainService), C.CString(keychainAccount)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	st := C.rm_kc_delete(svc, acc)
	if st != 0 && st != errSecItemNotFound {
		return kcError("remove the old vault key from the Keychain", st)
	}
	return nil
}

func kcError(what string, st C.OSStatus) error {
	msg := ""
	if p := C.rm_kc_message(st); p != nil {
		msg = C.GoString(p)
		C.free(unsafe.Pointer(p))
	}
	if msg == "" {
		msg = "unknown error"
	}
	return fmt.Errorf("couldn't %s: %s (OSStatus %d)", what, msg, int(st))
}

const devMode = false

func newKeyProvider(create bool) keyProvider { return keychainKey{create: create} }

func resetKey() error { return kcDelete() }

func isKeyMissing(err error) bool { return errors.Is(err, errKeyMissing) }

func keyStorageName() string { return "macOS Keychain" }
