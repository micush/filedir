package main

// The sign-in is kept in the Windows Credential Manager, encrypted for this account.

import (
	"unsafe"
)

type credential struct {
	Flags, Type     uint32
	Target, Comment *uint16
	Written         [2]uint32
	BlobSize        uint32
	Blob            *byte
	Persist         uint32
	AttributeCount  uint32
	Attributes      uintptr
	TargetAlias     *uint16
	UserName        *uint16
}

var (
	pCredWrite  = advapi32.NewProc("CredWriteW")
	pCredRead   = advapi32.NewProc("CredReadW")
	pCredDelete = advapi32.NewProc("CredDeleteW")
	pCredFree   = advapi32.NewProc("CredFree")
)

const (
	generic      = 1
	thisComputer = 2
)

// keyring is one secret, under a name of its own.
type keyring struct{ target string }

func (k *keyring) Get() (string, bool) {
	var p uintptr
	if r, _, _ := pCredRead.Call(ref(utf(k.target)), generic, 0, ref(&p)); r == 0 {
		return "", false
	}
	defer pCredFree.Call(p)
	c := (*credential)(at(p))
	if c.BlobSize == 0 || c.Blob == nil {
		return "", false
	}
	return string(unsafe.Slice(c.Blob, c.BlobSize)), true
}

func (k *keyring) Set(secret string) bool {
	if have, ok := k.Get(); ok && have == secret {
		return true
	}
	b := []byte(secret)
	if len(b) == 0 || len(b) > 2560 {
		return false
	}
	c := credential{Type: generic, Target: utf(k.target), BlobSize: uint32(len(b)), Blob: &b[0], Persist: thisComputer, UserName: utf(title)}
	if r, _, _ := pCredWrite.Call(ref(&c), 0); r == 0 {
		return false
	}
	got, ok := k.Get()
	return ok && got == secret
}

func (k *keyring) Delete() { pCredDelete.Call(ref(utf(k.target)), generic, 0) }
