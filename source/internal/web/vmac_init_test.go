package web

import (
	"filedir/internal/core"
)

func init() { core.VmacAutoOff.Store(true) }
