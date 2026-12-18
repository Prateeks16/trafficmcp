package summary

import "regexp"

// dataKeys describe keys of a JSON object that are values themselves, and not
// the name of a field.
var dataKeys = []*regexp.Regexp{
	regexp.MustCompile(`^-?\d+(\.\d+)?$`),                                 // number
	regexp.MustCompile(`^v?\d+(\.\d+)+([-+].+)?$`),                        // version, such as 1.0.0-beta.2
	regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`), // UUID
	regexp.MustCompile(`(?i)^[0-9a-f]{12,}$`),                             // hash
	regexp.MustCompile(`^\d{4}-\d{2}(-\d{2}([T ].+)?)?$`),                 // date, maybe with a time
	regexp.MustCompile(`^\d{1,2}:\d{2}(:\d{2})?$`),                        // time
	regexp.MustCompile(`^[^\s@]+@[^\s@]+$`),                               // email
	regexp.MustCompile(`(?i)^([a-z0-9-]+\.)+[a-z]{2,}(:\d+)?$`),           // host
	regexp.MustCompile(`(?i)^[a-z0-9.-]+:\d+$`),                           // host with a port
}

// Other IDs are a long row of letters and digits. Names of fields that long
// exist, but they rarely have a digit, and never all of them in one object.
var (
	longWord = regexp.MustCompile(`^[A-Za-z0-9_+/=-]{16,}$`)
	digit    = regexp.MustCompile(`\d`)
)

// allData reports whether every key looks like data.
func allData(keys []string) bool {
	for _, key := range keys {
		if !isData(key) {
			return false
		}
	}
	return true
}

func isData(key string) bool {
	for _, pattern := range dataKeys {
		if pattern.MatchString(key) {
			return true
		}
	}
	return longWord.MatchString(key) && digit.MatchString(key)
}
