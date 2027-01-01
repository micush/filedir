package core

// Private folders: every account that may write has one, which nobody else can open through filedir (files/private.go).

// PrivateName is the name a person's private folder goes by.  Nothing else may have it at the top of the shared files.
const PrivateName = "private"

// PrivateMoved is where something of that name that was there before is moved to.
const PrivateMoved = "private-shared"

// PrivateDefaultGB is the size limit of a private folder where none has been set.
const PrivateDefaultGB = 10

// PrivateMaxGB is the largest limit that can be set.
const PrivateMaxGB = 1 << 20

// PrivateLimitGB is the limit of the private folder key: its own, or else the default.
func (f *FilesConfig) PrivateLimitGB(key string) int {
	if f != nil {
		if n := f.PrivateLimits[key]; n > 0 {
			return n
		}
		if f.PrivateGB > 0 {
			return f.PrivateGB
		}
	}
	return PrivateDefaultGB
}
