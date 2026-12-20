package com.looker.droidify.stavstore

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class StavPushTest {
    @Test
    fun serverBaseFromRepoUrl() {
        assertEquals("https://apk.lan.stavros.fi", StavPush.serverBase("https://apk.lan.stavros.fi/fdroid/repo"))
        assertEquals("https://apk.lan.stavros.fi", StavPush.serverBase("https://apk.lan.stavros.fi/fdroid/repo/"))
        assertEquals("http://10.0.2.2:18080", StavPush.serverBase("http://10.0.2.2:18080/fdroid/repo"))
        assertEquals("http://h:8080", StavPush.serverBase("http://h:8080/other/path"))
        assertNull(StavPush.serverBase(""))
        assertNull(StavPush.serverBase("not a url"))
    }
}
