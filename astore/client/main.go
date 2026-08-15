package main

import (
	acommands "github.com/ccontavalli/enkit/astore/client/commands"
	bcommands "github.com/ccontavalli/enkit/lib/client/commands"

	"github.com/ccontavalli/enkit/lib/client"
	"github.com/ccontavalli/enkit/lib/kflags/kcobra"

	"github.com/ccontavalli/enkit/lib/srand"
)

func main() {
	base := client.DefaultBaseFlags("astore", "enkit")
	root := acommands.New(base)

	set, populator, runner := kcobra.Runner(root.Command, nil, base.IdentityErrorHandler("astore login"))

	root.AddCommand(bcommands.NewLogin(base, srand.Default, populator).Command)

	base.Run(set, populator, runner)
}
