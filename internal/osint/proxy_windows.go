package osint

import (
	"fmt"
	"maps"
	"runtime"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

// windowsProxy is the proxy in the Windows settings, which browsers and many
// other programs use. The functions for it are in wininet.dll. They also tell
// running programs about a change, which editing the registry would not do.
type windowsProxy struct{}

// The names in Settings. The names in wininet.h are in the comments.
const (
	winFlags     = "flags"      // INTERNET_PER_CONN_FLAGS
	winServer    = "server"     // INTERNET_PER_CONN_PROXY_SERVER
	winBypass    = "bypass"     // INTERNET_PER_CONN_PROXY_BYPASS
	winScriptURL = "script_url" // INTERNET_PER_CONN_AUTOCONFIG_URL
)

// winConnection is the only connection. Windows has more for VPNs and modems,
// and those keep their own settings.
const winConnection = "LAN"

// Bits of the flags.
const (
	proxyTypeDirect = 1 // always set by Windows itself
	proxyTypeProxy  = 2 // use the server
)

// winBypassList is what goes around the proxy: names without a dot, and this
// machine.
const winBypassList = "<local>;localhost;127.*;[::1]"

func (windowsProxy) Point(s Settings, address string) (Settings, error) {
	out := maps.Clone(s)
	out[winFlags] = strconv.Itoa(proxyTypeDirect | proxyTypeProxy)
	out[winServer] = address
	out[winBypass] = winBypassList
	return out, nil // script_url can stay, as its flag is now off
}

func (windowsProxy) Uses(s Settings, address string) bool {
	flags, err := strconv.ParseUint(s[winFlags], 10, 32)
	return err == nil && flags&proxyTypeProxy != 0 && s[winServer] == address
}

var (
	wininet             = windows.NewLazySystemDLL("wininet.dll")
	internetQueryOption = wininet.NewProc("InternetQueryOptionW")
	internetSetOption   = wininet.NewProc("InternetSetOptionW")
	globalFree          = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
)

// Constants of wininet.h.
const (
	optionRefresh         = 37 // INTERNET_OPTION_REFRESH
	optionSettingsChanged = 39 // INTERNET_OPTION_SETTINGS_CHANGED
	optionPerConnection   = 75 // INTERNET_OPTION_PER_CONNECTION_OPTION

	perConnFlags     = 1
	perConnServer    = 2
	perConnBypass    = 3
	perConnScriptURL = 4

	// perConnFlagsUI reads the flags as the user has set them. Reading
	// perConnFlags instead can leave out "detect settings automatically", and
	// we would then switch that off when we restore.
	perConnFlagsUI = 10
)

// perConnOption is INTERNET_PER_CONN_OPTION. Its value is a union: a number, or
// a pointer to a text. Eight bytes fit both, with the right padding in front on
// 32 and 64 bit systems.
type perConnOption struct {
	option uint32
	value  uint64
}

func (o *perConnOption) number() *uint32 { return (*uint32)(unsafe.Pointer(&o.value)) }
func (o *perConnOption) text() **uint16  { return (**uint16)(unsafe.Pointer(&o.value)) }

// perConnOptionList is INTERNET_PER_CONN_OPTION_LIST.
type perConnOptionList struct {
	size       uint32
	connection *uint16 // nil means the LAN settings
	count      uint32
	failed     uint32
	options    *perConnOption
}

func newOptionList(options []perConnOption) *perConnOptionList {
	list := &perConnOptionList{count: uint32(len(options)), options: &options[0]}
	list.size = uint32(unsafe.Sizeof(*list))
	return list
}

func (windowsProxy) Read() (map[string]Settings, error) {
	options := []perConnOption{{option: perConnFlagsUI}, {option: perConnServer}, {option: perConnBypass}, {option: perConnScriptURL}}
	list := newOptionList(options)
	size := list.size
	ok, _, err := internetQueryOption.Call(0, optionPerConnection, uintptr(unsafe.Pointer(list)), uintptr(unsafe.Pointer(&size)))
	runtime.KeepAlive(options)
	if ok == 0 {
		return nil, fmt.Errorf("InternetQueryOption: %w", err)
	}
	return map[string]Settings{winConnection: {
		winFlags:     strconv.FormatUint(uint64(*options[0].number()), 10),
		winServer:    takeText(&options[1]),
		winBypass:    takeText(&options[2]),
		winScriptURL: takeText(&options[3]),
	}}, nil
}

// takeText copies a text that Windows has allocated for us, and frees it.
func takeText(o *perConnOption) string {
	pointer := *o.text()
	if pointer == nil {
		return ""
	}
	text := windows.UTF16PtrToString(pointer)
	globalFree.Call(uintptr(unsafe.Pointer(pointer)))
	return text
}

func (windowsProxy) Write(_ string, s Settings) error {
	flags, err := strconv.ParseUint(s[winFlags], 10, 32)
	if err != nil {
		return fmt.Errorf("the saved proxy flags are damaged: %w", err)
	}
	options := []perConnOption{{option: perConnFlags}, {option: perConnServer}, {option: perConnBypass}, {option: perConnScriptURL}}
	*options[0].number() = uint32(flags)

	// The options hold the pointers as numbers, where Go does not see them. Pin
	// keeps the texts in place until Windows has read them.
	var pinner runtime.Pinner
	defer pinner.Unpin()
	for i, name := range []string{winServer, winBypass, winScriptURL} {
		text, err := windows.UTF16PtrFromString(s[name])
		if err != nil {
			return err
		}
		pinner.Pin(text)
		options[i+1].value = uint64(uintptr(unsafe.Pointer(text)))
	}

	list := newOptionList(options)
	if err := setOption(optionPerConnection, unsafe.Pointer(list), list.size); err != nil {
		return err
	}
	runtime.KeepAlive(options)
	// Tell running programs to read the settings again.
	if err := setOption(optionSettingsChanged, nil, 0); err != nil {
		return err
	}
	return setOption(optionRefresh, nil, 0)
}

func setOption(option uintptr, value unsafe.Pointer, size uint32) error {
	ok, _, err := internetSetOption.Call(0, option, uintptr(value), uintptr(size))
	if ok == 0 {
		return fmt.Errorf("InternetSetOption %d: %w", option, err)
	}
	return nil
}
