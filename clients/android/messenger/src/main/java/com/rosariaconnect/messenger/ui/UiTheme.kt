package com.rosariaconnect.messenger.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.view.Gravity
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast
import com.google.android.material.button.MaterialButton
import com.google.android.material.card.MaterialCardView
import com.google.android.material.textfield.TextInputEditText
import com.google.android.material.textfield.TextInputLayout
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/**
 * Minimalist dark Material 3 design system for Rosaria Messenger.
 */
object UiTheme {
    val Bg = Color.parseColor("#0A0F1A")
    val Surface = Color.parseColor("#111827")
    val SurfaceAlt = Color.parseColor("#162033")
    val Border = Color.parseColor("#1F2937")
    val Primary = Color.parseColor("#38BDF8")
    val OnPrimary = Color.parseColor("#06131F")
    val BubbleOut = Color.parseColor("#0E3A5C")
    val BubbleIn = Color.parseColor("#182234")
    val TextPrimary = Color.parseColor("#F8FAFC")
    val TextSecondary = Color.parseColor("#94A3B8")
    val TextMuted = Color.parseColor("#64748B")
    val Success = Color.parseColor("#34D399")
    val Warning = Color.parseColor("#FBBF24")
    val Danger = Color.parseColor("#F87171")

    fun Context.dp(v: Int): Int = (v * resources.displayMetrics.density).toInt()

    fun shortHex(s: String, keep: Int = 8): String =
        if (s.length <= keep * 2 + 2) s else "${s.take(keep)}…${s.takeLast(keep)}"

    fun formatTime(epochSec: Long): String {
        if (epochSec <= 0) return ""
        return SimpleDateFormat("HH:mm", Locale.getDefault()).format(Date(epochSec * 1000L))
    }

    fun copyToClipboard(ctx: Context, label: String, text: String) {
        val cm = ctx.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        cm.setPrimaryClip(ClipData.newPlainText(label, text))
        Toast.makeText(ctx, "$label copied", Toast.LENGTH_SHORT).show()
    }

    fun card(ctx: Context, alt: Boolean = false): Pair<MaterialCardView, LinearLayout> {
        val card = MaterialCardView(ctx).apply {
            setCardBackgroundColor(if (alt) SurfaceAlt else Surface)
            radius = ctx.dp(14).toFloat()
            strokeWidth = ctx.dp(1)
            strokeColor = Border
            cardElevation = 0f
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { bottomMargin = ctx.dp(10) }
        }
        val box = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(14), ctx.dp(12), ctx.dp(14), ctx.dp(12))
        }
        card.addView(box)
        return card to box
    }

    fun heading(ctx: Context, text: String, sizeSp: Float = 17f): TextView = TextView(ctx).apply {
        this.text = text
        textSize = sizeSp
        setTextColor(TextPrimary)
        setTypeface(null, Typeface.BOLD)
    }

    fun caption(ctx: Context, text: String, color: Int = TextSecondary, sizeSp: Float = 13f): TextView =
        TextView(ctx).apply {
            this.text = text
            textSize = sizeSp
            setTextColor(color)
        }

    fun mono(ctx: Context, text: String = ""): TextView = TextView(ctx).apply {
        this.text = text
        textSize = 12f
        typeface = Typeface.MONOSPACE
        setTextColor(TextSecondary)
        setBackgroundColor(Bg)
        setPadding(ctx.dp(10), ctx.dp(8), ctx.dp(10), ctx.dp(8))
    }

    fun badge(ctx: Context, text: String, bgColor: Int = Primary, fgColor: Int = OnPrimary): TextView =
        TextView(ctx).apply {
            this.text = text
            textSize = 11f
            setTypeface(null, Typeface.BOLD)
            setTextColor(fgColor)
            gravity = Gravity.CENTER
            background = GradientDrawable().apply {
                setColor(bgColor)
                cornerRadius = ctx.dp(10).toFloat()
            }
            setPadding(ctx.dp(7), ctx.dp(2), ctx.dp(7), ctx.dp(2))
        }

    fun inputField(ctx: Context, hint: String, initial: String = ""): Pair<TextInputLayout, TextInputEditText> {
        val til = TextInputLayout(ctx).apply {
            this.hint = hint
            boxBackgroundMode = TextInputLayout.BOX_BACKGROUND_OUTLINE
            setBoxStrokeColorStateList(ColorStateList.valueOf(Border))
            defaultHintTextColor = ColorStateList.valueOf(TextSecondary)
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { bottomMargin = ctx.dp(8) }
        }
        val edit = TextInputEditText(ctx).apply {
            setText(initial)
            setTextColor(TextPrimary)
            textSize = 14f
        }
        til.addView(edit)
        return til to edit
    }

    fun primaryButton(ctx: Context, label: String, onClick: () -> Unit): MaterialButton =
        MaterialButton(ctx).apply {
            text = label
            setTextColor(OnPrimary)
            backgroundTintList = ColorStateList.valueOf(Primary)
            cornerRadius = ctx.dp(10)
            isAllCaps = false
            setOnClickListener { onClick() }
        }

    fun secondaryButton(ctx: Context, label: String, tint: Int = SurfaceAlt, fg: Int = TextPrimary, onClick: () -> Unit): MaterialButton =
        MaterialButton(ctx).apply {
            text = label
            setTextColor(fg)
            backgroundTintList = ColorStateList.valueOf(tint)
            cornerRadius = ctx.dp(10)
            isAllCaps = false
            setOnClickListener { onClick() }
        }
}
