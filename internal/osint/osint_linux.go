package osint

import (
	"os"
	"os/exec"
)

// SystemTrust returns the certificates in the bundle of the system. Adding and
// removing needs root rights, so the user gets the commands for that.
func SystemTrust() TrustStore { return linuxTrust{roots: SystemRoots} }

// SystemProxy returns the proxy settings of GNOME. For other desktops, the
// error is a ManualError.
func SystemProxy() (Proxy, error) {
	_, err := exec.LookPath("gsettings")
	if err != nil || !usesGNOMESettings(os.Getenv("XDG_CURRENT_DESKTOP")) {
		return nil, manualProxy()
	}
	return gnomeProxy{run: run}, nil
}

// SystemRoots returns all root certificates that the system trusts, as DER.
func SystemRoots() ([][]byte, error) { return rootsFromFiles(linuxBundles) }
