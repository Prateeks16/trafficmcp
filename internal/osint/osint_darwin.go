package osint

// SystemTrust returns the login keychain of the current user.
func SystemTrust() TrustStore { return macTrust{run: run} }

// SystemProxy returns the proxy settings of all network services.
func SystemProxy() (Proxy, error) { return macProxy{run: run}, nil }

// SystemRoots returns all root certificates that come with the system, as DER.
func SystemRoots() ([][]byte, error) { return macRoots(run) }
