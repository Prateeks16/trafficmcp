//go:build !windows && !darwin && !linux

package osint

// On all other systems, users have to do everything by hand.

// SystemTrust returns the certificates in the bundle of the system.
func SystemTrust() TrustStore { return linuxTrust{roots: SystemRoots} }

// SystemProxy always returns a ManualError.
func SystemProxy() (Proxy, error) { return nil, manualProxy() }

// SystemRoots returns all root certificates that the system trusts, as DER.
func SystemRoots() ([][]byte, error) { return rootsFromFiles(linuxBundles) }
