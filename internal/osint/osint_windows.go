package osint

// SystemTrust returns the root certificates of the current user.
func SystemTrust() TrustStore { return windowsTrust{} }

// SystemProxy returns the proxy settings of the current user.
func SystemProxy() (Proxy, error) { return windowsProxy{}, nil }

// SystemRoots returns all root certificates that the system trusts, as DER.
func SystemRoots() ([][]byte, error) { return windowsRoots() }
