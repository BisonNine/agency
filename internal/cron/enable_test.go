/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package cron

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnableSubcommand(t *testing.T) {
	fn := func() string { return "" }
	cmd := newEnableCommand(fn)

	require.NotNil(t, cmd)

	assert.Equal(t, "enable", cmd.Use)
	assert.Equal(t, "Enable a job", cmd.Short)

	assert.True(t, cmd.HasExample())
}
