package redact

import "strings"

// secretNames are the headers and fields whose values are always masked, in
// the form that plain returns.
var secretNames = map[string]bool{
	"accesstoken": true, "apikey": true, "auth": true, "authorization": true,
	"clientsecret": true, "cookie": true, "cookies": true, "idtoken": true,
	"jwt": true, "passphrase": true, "passwd": true, "password": true,
	"privatekey": true, "proxyauthorization": true, "pwd": true,
	"refreshtoken": true, "secret": true, "session": true,
	"sessionid": true, "setcookie": true, "sig": true, "signature": true,
	"token": true,
}

// secretParameters are secret only as a parameter of a URL or a form, as in
// OAuth's ?code= and Google's ?key=. In JSON, the same names mostly hold
// something that an agent needs to read: {"error":{"code":"invalid_grant"}}.
var secretParameters = map[string]bool{"code": true, "key": true}

// secretEndings catch the many longer names, such as X-Auth-Token,
// new_password and aws_secret_access_key. Numbers of tokens, as in
// "max_tokens", do not match.
var secretEndings = []string{
	"accesskey", "apikey", "authkey", "passwd", "password", "privatekey",
	"secret", "secretkey", "signature", "subscriptionkey", "token",
}

// secretName reports whether a header or field of this name holds a secret.
func secretName(name string) bool {
	name = plain(name)
	if secretNames[name] {
		return true
	}
	for _, ending := range secretEndings {
		if strings.HasSuffix(name, ending) {
			return true
		}
	}
	return false
}

// secretParameter is like secretName, for a parameter of a URL or a form.
func secretParameter(name string) bool {
	return secretParameters[plain(name)] || secretName(name)
}

// plain makes the different ways to write a name equal: access_token,
// Access-Token and accessToken all become "accesstoken".
func plain(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r == '.' || r == ' ' {
			return -1 // leave it out
		}
		return r
	}, strings.ToLower(name))
}
