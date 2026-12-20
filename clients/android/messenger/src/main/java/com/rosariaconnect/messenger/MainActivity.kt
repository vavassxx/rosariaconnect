package com.rosariaconnect.messenger

import android.content.Intent
import android.content.res.ColorStateList
import android.os.Bundle
import android.view.Gravity
import android.view.Menu
import android.view.View
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import androidx.fragment.app.Fragment
import com.google.android.material.bottomnavigation.BottomNavigationView
import com.rosariaconnect.messenger.data.ChatItem
import com.rosariaconnect.messenger.data.MessengerRepository
import com.rosariaconnect.messenger.ui.ChatThreadFragment
import com.rosariaconnect.messenger.ui.ChatsFragment
import com.rosariaconnect.messenger.ui.ContactsFragment
import com.rosariaconnect.messenger.ui.SettingsFragment
import com.rosariaconnect.messenger.ui.UiTheme

/**
 * Standalone Rosaria Messenger activity with Chats, Contacts, and Settings tabs
 * plus rosaria-chat://linked deep-link onboarding from RosariaConnect Wallet.
 */
class MainActivity : AppCompatActivity() {

    lateinit var repo: MessengerRepository
        private set

    private lateinit var fragmentContainer: FrameLayout
    private lateinit var bottomNav: BottomNavigationView

    companion object {
        private const val TAB_CHATS = 1
        private const val TAB_CONTACTS = 2
        private const val TAB_SETTINGS = 3
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.statusBarColor = UiTheme.Bg
        repo = MessengerRepository(applicationContext)

        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(UiTheme.Bg)
        }

        fragmentContainer = FrameLayout(this).apply {
            id = R.id.fragment_container
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                0,
                1f
            )
        }

        val navColors = ColorStateList(
            arrayOf(intArrayOf(android.R.attr.state_checked), intArrayOf()),
            intArrayOf(UiTheme.Primary, UiTheme.TextMuted)
        )
        bottomNav = BottomNavigationView(this).apply {
            setBackgroundColor(UiTheme.Surface)
            itemTextColor = navColors
            itemIconTintList = navColors
            menu.add(Menu.NONE, TAB_CHATS, 1, "Chats").setIcon(android.R.drawable.ic_menu_send)
            menu.add(Menu.NONE, TAB_CONTACTS, 2, "Contacts").setIcon(android.R.drawable.ic_menu_myplaces)
            menu.add(Menu.NONE, TAB_SETTINGS, 3, "Settings").setIcon(android.R.drawable.ic_menu_preferences)
            setOnItemSelectedListener { item ->
                supportFragmentManager.popBackStack(null, androidx.fragment.app.FragmentManager.POP_BACK_STACK_INCLUSIVE)
                when (item.itemId) {
                    TAB_CHATS -> showRootFragment(ChatsFragment())
                    TAB_CONTACTS -> showRootFragment(ContactsFragment())
                    TAB_SETTINGS -> showRootFragment(SettingsFragment())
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

        supportFragmentManager.addOnBackStackChangedListener {
            bottomNav.visibility = if (supportFragmentManager.backStackEntryCount == 0) View.VISIBLE else View.GONE
        }

        if (savedInstanceState == null) {
            showRootFragment(ChatsFragment())
        }

        repo.runAsync(
            work = { repo.ensureStarted() },
            onSuccess = { handleIncomingIntent(intent) },
            onError = { Toast.makeText(this, "Messenger start failed: ${it.message}", Toast.LENGTH_LONG).show() }
        )
    }

    override fun onDestroy() {
        repo.shutdown()
        super.onDestroy()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleIncomingIntent(intent)
    }

    private fun handleIncomingIntent(intent: Intent?) {
        val uri = intent?.data ?: return
        if (!uri.scheme.equals("rosaria-chat", ignoreCase = true)) return
        if (uri.host.equals("linked", ignoreCase = true)) {
            if (!repo.verifyLinkState(uri)) {
                Toast.makeText(this, "Rejected unsolicited or expired wallet link", Toast.LENGTH_LONG).show()
                return
            }
            val walletAddr = uri.getQueryParameter("wallet_address").orEmpty()
            android.app.AlertDialog.Builder(this)
                .setTitle("Confirm Wallet Link")
                .setMessage(
                    "Replace this Messenger E2EE identity with the derived key from RosariaConnect Wallet" +
                        (if (walletAddr.isNotBlank()) " (${UiTheme.shortHex(walletAddr)})" else "") + "?"
                )
                .setPositiveButton("Confirm Link") { _, _ ->
                    repo.runAsync(
                        work = { repo.applyWalletLinkUri(uri) },
                        onSuccess = { st ->
                            Toast.makeText(this, "Linked wallet identity ${UiTheme.shortHex(st.pubKey)}", Toast.LENGTH_LONG).show()
                            bottomNav.selectedItemId = TAB_CHATS
                            showRootFragment(ChatsFragment())
                        },
                        onError = {
                            android.util.Log.w("RosariaMessenger", "Wallet link failed: ${it.message}")
                            Toast.makeText(this, "Wallet link failed: ${it.message}", Toast.LENGTH_LONG).show()
                        }
                    )
                }
                .setNegativeButton("Cancel", null)
                .show()
        }
    }

    fun openChatThread(chat: ChatItem) {
        bottomNav.visibility = View.GONE
        supportFragmentManager.beginTransaction()
            .replace(fragmentContainer.id, ChatThreadFragment.newInstance(chat.chatId, chat.title, chat.kind, chat.peerPub))
            .addToBackStack("thread")
            .commit()
    }

    private fun showRootFragment(f: Fragment) {
        bottomNav.visibility = View.VISIBLE
        supportFragmentManager.beginTransaction()
            .replace(fragmentContainer.id, f)
            .commit()
    }
}
