package cluster

import (
	"filedir/internal/core"
)

func init() { core.VmacAutoOff.Store(true) }
