package com.kursatkaankara.fastshare

import android.app.Application

class FastShareApp : Application() {
    override fun onCreate() {
        super.onCreate()
        Core.init(this)
    }
}
