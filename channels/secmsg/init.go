/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package secmsg

import (
	"go.bison9.com/agency/channels"
)

func init() {
	channels.RegisterSecMsgFactory(NewFromConfig)
	channels.RegisterSecMsgDiscovery(DiscoverAccounts)
}
