package com.fabledsword.librarian.player

import android.content.Context
import android.hardware.Sensor
import android.hardware.SensorEvent
import android.hardware.SensorEventListener
import android.hardware.SensorManager
import android.os.SystemClock
import android.os.VibrationEffect
import android.os.Vibrator
import androidx.core.content.ContextCompat

/**
 * The accelerometer, listened to only while [watch] says so: a
 * sensor read all night for nothing is a battery spent for nothing. A shake
 * is answered with a short buzz to say it was felt — the room is dark.
 */
class ShakeWatch(
    private val context: Context,
    private val shaken: () -> Unit,
) {
    private var listener: SensorEventListener? = null

    fun watch(on: Boolean) {
        val sensors = context.getSystemService(SensorManager::class.java) ?: return
        if (!on) {
            listener?.let(sensors::unregisterListener)
            listener = null
        } else if (listener == null) {
            listener = listen(sensors)
        }
    }

    private fun listen(sensors: SensorManager): SensorEventListener? {
        val accelerometer = sensors.getDefaultSensor(Sensor.TYPE_ACCELEROMETER) ?: return null
        val detector = ShakeDetector()
        val listening =
            object : SensorEventListener {
                override fun onSensorChanged(event: SensorEvent) {
                    val (x, y, z) = event.values
                    if (detector.sample(x, y, z, SystemClock.elapsedRealtime())) felt()
                }

                override fun onAccuracyChanged(
                    sensor: Sensor?,
                    accuracy: Int,
                ) = Unit
            }
        sensors.registerListener(listening, accelerometer, SensorManager.SENSOR_DELAY_UI)
        return listening
    }

    private fun felt() {
        shaken()
        ContextCompat
            .getSystemService(context, Vibrator::class.java)
            ?.vibrate(VibrationEffect.createOneShot(BUZZ_MS, VibrationEffect.DEFAULT_AMPLITUDE))
    }

    private companion object {
        const val BUZZ_MS = 60L
    }
}
