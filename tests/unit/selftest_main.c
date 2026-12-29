// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Runs the driver's crypto self-test (software and AES-NI versions) on the host.

#include "check.h"
#include "luks_crypto.h"

static void check_selftest(bool hardware) {
    static uint8_t scratch[LUKS_SELFTEST_SCRATCH];
    luks_crypto_ctx context;
    int result = luks_crypto_selftest(hardware, scratch, &context);

    CHECK(!result, "the self-test with %s: %d", hardware ? "AES-NI" : "software", result);
}

int main(void) {
    luks_crypto_detect_cpu();
    check_selftest(false);

    if (luks_crypto_have_hw())
        check_selftest(true);

    return finish("crypto self-test");
}
