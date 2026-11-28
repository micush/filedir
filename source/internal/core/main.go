// filedir — FileDirector: a clustered, highly available file distribution system with an MCP server.  A cluster of nodes shares a VIP
// (the Distributed Gateway Load Balancing Protocol) and anycast addresses, every node keeps its own copy of the synced folders (write
// on any node, read on any node), files travel between the nodes like a swarm (a file is fetched from every node that has it, a few
// blocks from each at once), and MCP answers on the same addresses.
package core

import (
	"fmt"
	"os"
)

func Fatal(err error)           { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
func Fatalf(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...); os.Exit(1) }
