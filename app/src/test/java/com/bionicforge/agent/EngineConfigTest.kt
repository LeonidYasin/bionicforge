package com.bionicforge.agent

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class EngineConfigTest {
    @Test
    fun bindAndHealthUrlsMatchExpectedPort() {
        assertEquals("127.0.0.1:8790", ForgeService.BIND_ADDR)
        assertTrue(ForgeService.HEALTH_URL.startsWith("http://${ForgeService.BIND_ADDR}/"))
        assertTrue(ForgeService.UI_URL.startsWith("http://${ForgeService.BIND_ADDR}/"))
    }
}
