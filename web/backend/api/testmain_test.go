/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package api_test

import (
	"os"
	"testing"

	"go.bison9.com/agency/internal/gateway"
)

func TestMain(m *testing.M) {
	gateway.RegisterToolProvidersForTest()
	os.Exit(m.Run())
}
