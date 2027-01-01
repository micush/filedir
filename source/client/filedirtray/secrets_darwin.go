package main

// The sign-in is kept in the login keychain.

import (
	"runtime"

	"filedir/client/cocoa"
)

// keyring is one secret, under a name of its own.
type keyring struct{ account string }

const service = "FileDirector Sync"

// find gives the secret and the keychain's item for it; the caller releases the item.
func (k *keyring) find() (secret string, item uintptr, ok bool) {
	name, account := []byte(service), []byte(k.account)
	var n uint32
	var data, ref uintptr
	status := cocoa.Call(cocoa.Sym("SecKeychainFindGenericPassword"), 0, uintptr(len(name)), cocoa.Ptr(&name[0]),
		uintptr(len(account)), cocoa.Ptr(&account[0]), cocoa.Ptr(&n), cocoa.Ptr(&data), cocoa.Ptr(&ref))
	runtime.KeepAlive(name)
	runtime.KeepAlive(account)
	if int32(status) != 0 {
		return "", 0, false
	}
	b := make([]byte, n)
	if n > 0 && data != 0 {
		cocoa.Call(cocoa.Sym("memcpy"), cocoa.Ptr(&b[0]), data, uintptr(n))
	}
	cocoa.Call(cocoa.Sym("SecKeychainItemFreeContent"), 0, data)
	return string(b), ref, true
}

func release(item uintptr) {
	if item != 0 {
		cocoa.Call(cocoa.Sym("CFRelease"), item)
	}
}

func (k *keyring) Get() (string, bool) {
	secret, item, ok := k.find()
	release(item)
	return secret, ok && secret != ""
}

func (k *keyring) Set(secret string) bool {
	b := []byte(secret)
	if len(b) == 0 {
		return false
	}
	have, item, ok := k.find()
	defer release(item)
	switch {
	case ok && have == secret:
		return true
	case ok:
		cocoa.Call(cocoa.Sym("SecKeychainItemModifyAttributesAndData"), item, 0, uintptr(len(b)), cocoa.Ptr(&b[0]))
	default:
		name, account := []byte(service), []byte(k.account)
		cocoa.Call(cocoa.Sym("SecKeychainAddGenericPassword"), 0, uintptr(len(name)), cocoa.Ptr(&name[0]),
			uintptr(len(account)), cocoa.Ptr(&account[0]), uintptr(len(b)), cocoa.Ptr(&b[0]), 0)
		runtime.KeepAlive(name)
		runtime.KeepAlive(account)
	}
	runtime.KeepAlive(b)
	got, ok := k.Get()
	return ok && got == secret
}

func (k *keyring) Delete() {
	if _, item, ok := k.find(); ok {
		cocoa.Call(cocoa.Sym("SecKeychainItemDelete"), item)
		release(item)
	}
}
