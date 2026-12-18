package osint

import (
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// windowsTrust is the store "Trusted Root Certification Authorities" of the
// current user. It needs no administrator rights, but Windows asks the user
// before every change.
type windowsTrust struct{}

// openRoots opens the store. location is the current user or the machine.
func openRoots(location, flags uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return 0, err
	}
	store, err := windows.CertOpenStore(windows.CERT_STORE_PROV_SYSTEM_W, 0, 0,
		location|windows.CERT_STORE_OPEN_EXISTING_FLAG|flags, uintptr(unsafe.Pointer(name)))
	runtime.KeepAlive(name) // the call above has it only as a number
	if err != nil {
		return 0, fmt.Errorf("open the Windows root certificates: %w", err)
	}
	return store, nil
}

// eachRoot calls visit for every certificate in the store, until it returns
// false. The certificate is only valid during that call.
func eachRoot(store windows.Handle, visit func(*windows.CertContext) bool) error {
	var current *windows.CertContext
	for {
		// This frees the one before. At the end, it returns "not found".
		next, err := windows.CertEnumCertificatesInStore(store, current)
		if errors.Is(err, syscall.Errno(windows.CRYPT_E_NOT_FOUND)) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the Windows root certificates: %w", err)
		}
		if !visit(next) {
			return windows.CertFreeCertificateContext(next)
		}
		current = next
	}
}

// encoded returns the bytes of the certificate, without copying them.
func encoded(cert *windows.CertContext) []byte {
	return unsafe.Slice(cert.EncodedCert, cert.Length)
}

// find returns our certificate in the store, or nil. The caller has to free it.
// It compares all bytes, so it cannot be a similar one.
func find(store windows.Handle, cert *x509.Certificate) (*windows.CertContext, error) {
	var found *windows.CertContext
	err := eachRoot(store, func(candidate *windows.CertContext) bool {
		if bytes.Equal(encoded(candidate), cert.Raw) {
			found = windows.CertDuplicateCertificateContext(candidate)
		}
		return found == nil
	})
	return found, err
}

func (windowsTrust) Contains(cert *x509.Certificate) (bool, error) {
	store, err := openRoots(windows.CERT_SYSTEM_STORE_CURRENT_USER, windows.CERT_STORE_READONLY_FLAG)
	if err != nil {
		return false, err
	}
	defer windows.CertCloseStore(store, 0)
	found, err := find(store, cert)
	if err != nil || found == nil {
		return false, err
	}
	return true, windows.CertFreeCertificateContext(found)
}

func (windowsTrust) Add(cert *x509.Certificate, _ string) error {
	store, err := openRoots(windows.CERT_SYSTEM_STORE_CURRENT_USER, 0)
	if err != nil {
		return err
	}
	defer windows.CertCloseStore(store, 0)
	added, err := windows.CertCreateCertificateContext(windows.X509_ASN_ENCODING, &cert.Raw[0], uint32(len(cert.Raw)))
	if err != nil {
		return err
	}
	defer windows.CertFreeCertificateContext(added)
	return explain(windows.CertAddCertificateContextToStore(store, added, windows.CERT_STORE_ADD_USE_EXISTING, nil))
}

func (windowsTrust) Remove(cert *x509.Certificate) error {
	store, err := openRoots(windows.CERT_SYSTEM_STORE_CURRENT_USER, 0)
	if err != nil {
		return err
	}
	defer windows.CertCloseStore(store, 0)
	found, err := find(store, cert)
	if err != nil || found == nil {
		return err
	}
	return explain(windows.CertDeleteCertificateFromStore(found)) // also frees it
}

// explain translates the error for "No" in the dialog. It comes in two forms.
func explain(err error) error {
	const cancelled = syscall.Errno(0x800704C7) // ERROR_CANCELLED as an HRESULT
	if errors.Is(err, windows.ERROR_CANCELLED) || errors.Is(err, cancelled) {
		return errors.New("you answered No in the Windows dialog, so nothing has changed")
	}
	return err
}

// windowsRoots returns the roots of the user and the machine. Most are in both,
// and the caller drops the copies.
func windowsRoots() ([][]byte, error) {
	var roots [][]byte
	for _, location := range []uint32{windows.CERT_SYSTEM_STORE_CURRENT_USER, windows.CERT_SYSTEM_STORE_LOCAL_MACHINE} {
		store, err := openRoots(location, windows.CERT_STORE_READONLY_FLAG)
		if err != nil {
			return nil, err
		}
		err = eachRoot(store, func(cert *windows.CertContext) bool {
			roots = append(roots, bytes.Clone(encoded(cert)))
			return true
		})
		windows.CertCloseStore(store, 0)
		if err != nil {
			return nil, err
		}
	}
	return roots, nil
}
