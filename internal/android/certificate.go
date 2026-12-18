package android

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// RemoteCertificate is the public PEM certificate, with the .crt extension
// used by Android's certificate picker.
const RemoteCertificate = "/sdcard/Download/trafficmcp-ca.crt"

// ShowInstall opens an installer on older Android, or Security Settings on
// Android 11 and later. The user confirms the CA installation on the device.
func (d *Device) ShowInstall(ctx context.Context, out io.Writer) {
	fmt.Fprintf(out, "Copied the public CA certificate to %s.\n", RemoteCertificate)
	if !d.openInstallScreen(ctx) {
		fmt.Fprintln(out, "Open Settings on the device to install the CA certificate.")
	}
	fmt.Fprint(out, installSteps)
}

func (d *Device) openInstallScreen(ctx context.Context) bool {
	value, _ := d.run(ctx, "shell", "getprop", "ro.build.version.sdk")
	sdk, _ := strconv.Atoi(strings.TrimSpace(value))
	// ACTION_VIEW passes the file to the certificate installer. The INSTALL
	// action expects certificate bytes as extras or opens a file picker.
	if sdk > 0 && sdk < 30 && d.startActivity(ctx, "android.intent.action.VIEW",
		"-n", "com.android.certinstaller/.CertInstallerMain",
		"-t", "application/x-x509-ca-cert", "-d", "file://"+RemoteCertificate) {
		return true
	}
	return d.startActivity(ctx, "android.settings.SECURITY_SETTINGS")
}

func (d *Device) startActivity(ctx context.Context, action string, args ...string) bool {
	stdout, stderr, err := d.adb.Run(ctx, d.serial, append([]string{"shell", "am", "start", "-a", action}, args...)...)
	output := stdout + stderr // some Android versions print errors with exit status 0
	return err == nil && !strings.Contains(output, "Error") && !strings.Contains(output, "Exception")
}

const installSteps = `On Android 11 and later, open Settings > Security > Encryption & credentials > Install a certificate > CA certificate.
Pick trafficmcp-ca.crt from Downloads and confirm the installation.
Remove the installed CA from Settings > Security > Encryption & credentials > Trusted credentials > User when finished debugging.

For your debug build, add res/xml/network_security_config.xml (or merge into your existing file):
<network-security-config>
    <debug-overrides>
        <trust-anchors>
            <certificates src="user" />
        </trust-anchors>
    </debug-overrides>
</network-security-config>
Add android:networkSecurityConfig="@xml/network_security_config" to <application> in AndroidManifest.xml.
Release builds and most store apps ignore user CAs by default. App-specific certificate pinning can still prevent HTTPS capture.
`
