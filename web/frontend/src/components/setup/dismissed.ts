/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// SETUP_DISMISSED_KEY is set when the user cancels the wizard, so the first-run
// redirect (which sends unconfigured installs to /setup) doesn't immediately
// bounce them back this session. Kept in its own module so the index route can
// import it without pulling in the full wizard component.
export const SETUP_DISMISSED_KEY = "agency.setupDismissed"
