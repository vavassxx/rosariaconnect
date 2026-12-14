package com.rosariaconnect.wallet

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.os.Build
import android.os.Bundle
import android.view.Gravity
import android.view.Menu
import android.view.View
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import androidx.core.app.ActivityCompat
import androidx.core.content.ContextCompat
import androidx.fragment.app.Fragment
import com.google.android.material.bottomnavigation.BottomNavigationView
import com.rosariaconnect.wallet.data.WalletRepository
import com.rosariaconnect.wallet.ui.ChatFragment
import com.rosariaconnect.wallet.ui.NetworkFragment
import com.rosariaconnect.wallet.ui.OnboardingFragment
import com.rosariaconnect.wallet.ui.SettingsFragment
import com.rosariaconnect.wallet.ui.Theme
import com.rosariaconnect.wallet.ui.WalletFragment

/**
 * Minimal shell activity hosting Onboarding or the 4-tab RosariaConnect interface.
 */
class MainActivity : AppCompatActivity() {

    lateinit var repo: WalletRepository
        private set

    private lateinit var fragmentContainer: FrameLayout
    private lateinit var bottomNav: BottomNavigationView

    companion object {
        private const val TAB_WALLET = 1
        private const val TAB_CHAT = 2
        private const val TAB_NETWORK = 3
        private const val TAB_SETTINGS = 4
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.statusBarColor = Theme.Bg
        repo = WalletRepository(applicationContext)
        requestNotificationPermissionIfNeeded()

        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(Theme.Bg)
        }

        fragmentContainer = FrameLayout(this).apply {
            id = View.generateViewId()
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                0,
                1f
            )
        }

        val navColors = ColorStateList(
            arrayOf(intArrayOf(android.R.attr.state_checked), intArrayOf()),
            intArrayOf(Theme.Primary, Theme.TextMuted)
        )
        bottomNav = BottomNavigationView(this).apply {
            setBackgroundColor(Theme.Surface)
            itemTextColor = navColors
            itemIconTintList = navColors
            menu.add(Menu.NONE, TAB_WALLET, 1, "Wallet").setIcon(android.R.drawable.ic_menu_myplaces)
            menu.add(Menu.NONE, TAB_CHAT, 2, "Chat").setIcon(android.R.drawable.ic_menu_send)
            menu.add(Menu.NONE, TAB_NETWORK, 3, "Network").setIcon(android.R.drawable.ic_menu_compass)
            menu.add(Menu.NONE, TAB_SETTINGS, 4, "Settings").setIcon(android.R.drawable.ic_menu_preferences)
            setOnItemSelectedListener { item ->
                when (item.itemId) {
                    TAB_WALLET -> showFragment(WalletFragment())
                    TAB_CHAT -> showFragment(ChatFragment())
                    TAB_NETWORK -> showFragment(NetworkFragment())
                    TAB_SETTINGS -> showFragment(SettingsFragment())
                }
                true
            }
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { gravity = Gravity.BOTTOM }
        }

        root.addView(fragmentContainer)
        root.addView(bottomNav)
        setContentView(root)

        if (savedInstanceState == null) {
            captureDeepLink(intent)
            if (repo.isUnlocked()) onWalletReady() else showOnboarding()
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        captureDeepLink(intent)
        if (repo.isUnlocked()) {
            applyPendingDeepLink()
        }
    }

    fun onWalletReady() {
        bottomNav.visibility = View.VISIBLE
        if (repo.pendingLink != null) {
            applyPendingDeepLink()
            return
        }
        bottomNav.selectedItemId = TAB_WALLET
        showFragment(WalletFragment())
    }

    private fun captureDeepLink(intent: Intent?) {
        val raw = intent?.dataString ?: return
        if (!raw.startsWith("rosaria://", ignoreCase = true)) return
        try {
            repo.pendingLink = repo.parseDeepLink(raw)
        } catch (e: Exception) {
            Toast.makeText(this, "Invalid rosaria:// link: ${e.message}", Toast.LENGTH_LONG).show()
        }
    }

    private fun applyPendingDeepLink() {
        val link = repo.pendingLink ?: return
        when (link.optString("action")) {
            "connect" -> {
                repo.pendingLink = null
                val rpc = link.optString("rpc")
                val relay = link.optString("relay")
                val svcName = link.optString("name").ifEmpty { "Service" }
                if (rpc.isNotEmpty()) repo.rpcUrl = rpc
                if (relay.isNotEmpty()) repo.relayMaddr = relay
                repo.addLog("Connected $svcName via rosaria://")
                repo.notifications.post("Service Connected", "$svcName linked to wallet")
                Toast.makeText(this, "Connected: $svcName", Toast.LENGTH_LONG).show()
                bottomNav.selectedItemId = TAB_NETWORK
                showFragment(NetworkFragment())
            }
            "pay" -> {
                bottomNav.selectedItemId = TAB_WALLET
                showFragment(WalletFragment())
            }
            "chat" -> {
                bottomNav.selectedItemId = TAB_CHAT
                showFragment(ChatFragment())
            }
            "sign" -> {
                repo.pendingLink = null
                val ch = link.optString("challenge")
                repo.runAsync(
                    work = { repo.signAuthChallenge(ch) },
                    onSuccess = { res ->
                        Theme.copyToClipboard(this, "Signed Challenge", res.toString())
                        Toast.makeText(this, "Challenge signed & copied", Toast.LENGTH_LONG).show()
                    },
                    onError = { Toast.makeText(this, it.message, Toast.LENGTH_LONG).show() }
                )
                bottomNav.selectedItemId = TAB_WALLET
                showFragment(WalletFragment())
            }
        }
    }

    fun lockWallet() {
        repo.lock()
        showOnboarding()
    }

    private fun showOnboarding() {
        bottomNav.visibility = View.GONE
        showFragment(OnboardingFragment())
    }

    private fun showFragment(f: Fragment) {
        supportFragmentManager.beginTransaction()
            .replace(fragmentContainer.id, f)
            .commit()
    }

    private fun requestNotificationPermissionIfNeeded() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            if (ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS)
                != PackageManager.PERMISSION_GRANTED
            ) {
                ActivityCompat.requestPermissions(this, arrayOf(Manifest.permission.POST_NOTIFICATIONS), 1001)
            }
        }
    }
}
