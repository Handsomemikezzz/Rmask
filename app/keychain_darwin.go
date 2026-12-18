//go:build darwin && !rmaskdev

package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#cgo CFLAGS: -Wno-deprecated-declarations
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

// rm_kc confines every call to one keychain file; tests only. NULL means the
// user's default keychains.
static SecKeychainRef rm_kc = NULL;

static CFMutableDictionaryRef rm_query(CFStringRef svc, CFStringRef acc) {
	CFMutableDictionaryRef q = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFDictionarySetValue(q, kSecClass, kSecClassGenericPassword);
	CFDictionarySetValue(q, kSecAttrService, svc);
	CFDictionarySetValue(q, kSecAttrAccount, acc);
	if (rm_kc != NULL) {
		CFArrayRef list = CFArrayCreate(NULL, (const void **)&rm_kc, 1, &kCFTypeArrayCallBacks);
		CFDictionarySetValue(q, kSecMatchSearchList, list);
		CFRelease(list);
	}
	return q;
}

// rm_kc_get copies the item's data into a malloc'd buffer the caller frees.
static OSStatus rm_kc_get(const char *service, const char *account, void **out, long *outLen) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFMutableDictionaryRef q = rm_query(svc, acc);
	CFDictionarySetValue(q, kSecReturnData, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitOne);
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

// rm_open_access makes an access object whose read ("decrypt") entries trust
// any application and never prompt, like "Allow all applications to access
// this item" in Keychain Access.
static OSStatus rm_open_access(CFStringRef label, SecAccessRef *out) {
	OSStatus st = SecAccessCreate(label, NULL, out);
	if (st != errSecSuccess) return st;
	CFArrayRef acls = (CFArrayRef)SecAccessCopyMatchingACLList(*out, kSecACLAuthorizationDecrypt);
	if (acls == NULL || CFArrayGetCount(acls) == 0) st = errSecInternalComponent;
	for (CFIndex i = 0; st == errSecSuccess && i < CFArrayGetCount(acls); i++) {
		st = SecACLSetContents((SecACLRef)CFArrayGetValueAtIndex(acls, i), NULL, label, 0);
	}
	if (acls != NULL) CFRelease(acls);
	if (st != errSecSuccess) { CFRelease(*out); *out = NULL; }
	return st;
}

// rm_kc_add stores the item. With open == 0 it gets the default access: only
// the application that created it may read it without asking (the fallback
// when an open item can't be written).
static OSStatus rm_kc_add(const char *service, const char *account, const void *data, long len, const char *label, int open) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFStringRef lab = CFStringCreateWithCString(NULL, label, kCFStringEncodingUTF8);
	OSStatus st = errSecSuccess;
	SecAccessRef access = NULL;
	if (open) st = rm_open_access(lab, &access);
	if (st == errSecSuccess) {
		CFDataRef d = CFDataCreate(NULL, data, len);
		CFMutableDictionaryRef q = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
		CFDictionarySetValue(q, kSecClass, kSecClassGenericPassword);
		CFDictionarySetValue(q, kSecAttrService, svc);
		CFDictionarySetValue(q, kSecAttrAccount, acc);
		CFDictionarySetValue(q, kSecAttrLabel, lab);
		CFDictionarySetValue(q, kSecValueData, d);
		if (access != NULL) CFDictionarySetValue(q, kSecAttrAccess, access);
		if (rm_kc != NULL) CFDictionarySetValue(q, kSecUseKeychain, rm_kc);
		st = SecItemAdd(q, NULL);
		CFRelease(q); CFRelease(d);
	}
	if (access != NULL) CFRelease(access);
	CFRelease(lab); CFRelease(svc); CFRelease(acc);
	return st;
}

// rm_kc_is_open sets *open to 1 when every entry that allows reading the item
// trusts any application. Reading an item's access never prompts.
static OSStatus rm_kc_is_open(const char *service, const char *account, int *open) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFMutableDictionaryRef q = rm_query(svc, acc);
	CFDictionarySetValue(q, kSecReturnRef, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitOne);
	CFTypeRef item = NULL;
	OSStatus st = SecItemCopyMatching(q, &item);
	CFRelease(q); CFRelease(svc); CFRelease(acc);
	*open = 0;
	if (st != errSecSuccess) return st;
	SecAccessRef access = NULL;
	st = SecKeychainItemCopyAccess((SecKeychainItemRef)item, &access);
	CFRelease(item);
	if (st != errSecSuccess) return st;
	CFArrayRef acls = (CFArrayRef)SecAccessCopyMatchingACLList(access, kSecACLAuthorizationDecrypt);
	CFRelease(access);
	if (acls == NULL) return errSecSuccess;
	*open = CFArrayGetCount(acls) > 0;
	for (CFIndex i = 0; st == errSecSuccess && i < CFArrayGetCount(acls); i++) {
		CFArrayRef apps = NULL;
		CFStringRef desc = NULL;
		SecKeychainPromptSelector sel = 0;
		st = SecACLCopyContents((SecACLRef)CFArrayGetValueAtIndex(acls, i), &apps, &desc, &sel);
		if (apps != NULL) { *open = 0; CFRelease(apps); }
		if (desc != NULL) CFRelease(desc);
	}
	CFRelease(acls);
	if (st != errSecSuccess) *open = 0;
	return st;
}

static OSStatus rm_kc_delete(const char *service, const char *account) {
	CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
	CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
	CFMutableDictionaryRef q = rm_query(svc, acc);
	OSStatus st = SecItemDelete(q);
	CFRelease(q); CFRelease(svc); CFRelease(acc);
	return st;
}

// rm_test_keychain creates (or, with create == 0, deletes) a scratch keychain
// file and confines all calls to it, with prompts turned off; tests only.
static OSStatus rm_test_keychain(const char *path, const char *password, int create) {
	if (!create) {
		OSStatus st = rm_kc != NULL ? SecKeychainDelete(rm_kc) : errSecSuccess;
		if (rm_kc != NULL) CFRelease(rm_kc);
		rm_kc = NULL;
		SecKeychainSetUserInteractionAllowed(true);
		return st;
	}
	SecKeychainSetUserInteractionAllowed(false);
	return SecKeychainCreate(path, (UInt32)strlen(password), password, false, NULL, &rm_kc);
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

	"rmask/local"
)

// The service and account names are a contract: renaming them loses every
// existing vault (and the local proxy's key material). They are variables
// only so tests can use their own.
var (
	keychainService = "dev.rmask.vault"
	keychainAccount = "vault-key-v1"
	// localKEKAccount holds the local proxy's key-encryption key, a second
	// item under the same service. It is separate from the vault key:
	// ResetVault never removes it, and it never opens the vault.
	localKEKAccount = "local-kek-v1"
)

const (
	keychainLabel       = "Rmask vault key"
	localKEKLabel       = "Rmask local proxy key"
	errSecItemNotFound  = -25300
	errSecDuplicateItem = -25299
)

var (
	errKeyMissing = errors.New("the vault key is not in the Keychain")
	errKEKMissing = errors.New("the local proxy key is not in the Keychain")
)

// kcItem names one generic password item and how errors speak of it.
type kcItem struct {
	service, account, label string
	what                    string // "vault key", in error messages
	missing                 error
}

func vaultItem() kcItem {
	return kcItem{keychainService, keychainAccount, keychainLabel, "vault key", errKeyMissing}
}

func kekItem() kcItem {
	return kcItem{keychainService, localKEKAccount, localKEKLabel, "local proxy key", errKEKMissing}
}

// keychainKey keeps the vault's 32-byte key as a generic password item in the
// user's login Keychain. The key never leaves the process except to the
// Keychain itself.
//
// The item lets any app running as the user read it without asking. With the
// default access only the build that wrote it could, and since Rmask is
// ad-hoc signed every update or rebuild made macOS ask for the login password.
type keychainKey struct {
	create bool // make a key when there is none
}

func (k keychainKey) Key() ([]byte, error) { return vaultItem().key(k.create) }

// keychainKEK is the local proxy's KEK (local.KeyProvider) in its own
// Keychain item, with the vault key's access rules. A key is made only when
// create is true (the proxy's first run: no key material and no mappings);
// otherwise a missing item is an error, never silently replaced.
type keychainKEK struct{}

func (keychainKEK) KEK(create bool) ([]byte, error) { return kekItem().key(create) }

// key reads the item's 32-byte key, making one when there is none and create
// is set.
func (it kcItem) key(create bool) ([]byte, error) {
	b, err := it.get()
	if err == nil {
		if len(b) != 32 {
			return nil, errors.New("the Keychain item for Rmask holds an invalid key")
		}
		// An item written by an earlier version trusts only that build. Best
		// effort: the key is already in hand, so a failure only means the next
		// launch may ask again.
		_ = it.openAccess(b)
		return b, nil
	}
	if !errors.Is(err, it.missing) || !create {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := it.add(key, true); err != nil {
		if errors.Is(err, errDuplicate) {
			return it.get()
		}
		return nil, err
	}
	return key, nil
}

// openAccess lets any app read an item that trusts only certain builds.
// Changing an item's access in place always makes macOS ask for the login
// password, but deleting an item does not, so it is written again with the
// same key.
func (it kcItem) openAccess(key []byte) error {
	open, err := it.isOpen()
	if err != nil || open {
		return err
	}
	if err := it.delete(); err != nil {
		return err
	}
	if err := it.add(key, true); err != nil {
		// never leave the key out of the Keychain: put it back as it was
		if err2 := it.add(key, false); err2 != nil {
			return err2
		}
		return err
	}
	return nil
}

var errDuplicate = errors.New("duplicate keychain item")

// The vault item's operations, as the vault code and its tests use them.
func kcGet() ([]byte, error)            { return vaultItem().get() }
func kcAdd(key []byte, open bool) error { return vaultItem().add(key, open) }
func kcIsOpen() (bool, error)           { return vaultItem().isOpen() }
func kcDelete() error                   { return vaultItem().delete() }

func (it kcItem) get() ([]byte, error) {
	svc, acc := C.CString(it.service), C.CString(it.account)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	var out unsafe.Pointer
	var n C.long
	st := C.rm_kc_get(svc, acc, &out, &n)
	if st == errSecItemNotFound {
		return nil, it.missing
	}
	if st != 0 {
		return nil, kcError("read the "+it.what+" from the Keychain", st)
	}
	defer C.free(out)
	b := C.GoBytes(out, C.int(n))
	// wipe the C copy before freeing it
	C.memset(out, 0, C.size_t(n))
	return b, nil
}

func (it kcItem) add(key []byte, open bool) error {
	svc, acc, lab := C.CString(it.service), C.CString(it.account), C.CString(it.label)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	defer C.free(unsafe.Pointer(lab))
	o := C.int(0)
	if open {
		o = 1
	}
	st := C.rm_kc_add(svc, acc, unsafe.Pointer(&key[0]), C.long(len(key)), lab, o)
	if st == errSecDuplicateItem {
		return errDuplicate
	}
	if st != 0 {
		return kcError("store the "+it.what+" in the Keychain", st)
	}
	return nil
}

func (it kcItem) isOpen() (bool, error) {
	svc, acc := C.CString(it.service), C.CString(it.account)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	var open C.int
	st := C.rm_kc_is_open(svc, acc, &open)
	if st == errSecItemNotFound {
		return false, it.missing
	}
	if st != 0 {
		return false, kcError("check which apps may read the "+it.what, st)
	}
	return open != 0, nil
}

func (it kcItem) delete() error {
	svc, acc := C.CString(it.service), C.CString(it.account)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	st := C.rm_kc_delete(svc, acc)
	if st != 0 && st != errSecItemNotFound {
		return kcError("remove the old "+it.what+" from the Keychain", st)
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

// useTestKeychain confines the Keychain calls to a new scratch keychain file
// with prompts off, until the returned function deletes it; tests only.
func useTestKeychain(path, password string) (func(), error) {
	p, pw := C.CString(path), C.CString(password)
	defer C.free(unsafe.Pointer(p))
	defer C.free(unsafe.Pointer(pw))
	if st := C.rm_test_keychain(p, pw, 1); st != 0 {
		return nil, kcError("create a test keychain", st)
	}
	return func() { C.rm_test_keychain(nil, nil, 0) }, nil
}

const devMode = false

func newKeyProvider(_ string, create bool) keyProvider { return keychainKey{create: create} }

// proxyKeyProvider is the local proxy's KEK: its own Keychain item.
func proxyKeyProvider(string) local.KeyProvider { return keychainKEK{} }

func resetKey(string) error { return kcDelete() }

func isKeyMissing(err error) bool { return errors.Is(err, errKeyMissing) }

func keyStorageName() string { return "macOS Keychain" }
