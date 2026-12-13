package com.xiaoxi.mycode

import com.xiaoxi.mycode.ui.sheets.QRScanGate
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class QRScanGateTest {
    @Test fun scanResumesAfterPairingAttempt() {
        val scan = QRScanGate()
        val first = "mycode://pair?code=TEST0001"
        val second = "mycode://pair?code=TEST0002"
        assertTrue(scan.begin(first, 0))
        assertFalse(scan.begin(second, 100))
        scan.finish()
        assertFalse(scan.begin(first, 200))
        assertTrue(scan.begin(second, 300))
        scan.finish()
        assertFalse(scan.begin(second, 900))
        assertTrue(scan.begin(second, 2000))
    }
}
