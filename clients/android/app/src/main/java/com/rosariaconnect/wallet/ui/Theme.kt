package com.rosariaconnect.wallet.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.Typeface
import android.text.InputType
import android.view.View
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast
import com.google.android.material.button.MaterialButton
import com.google.android.material.card.MaterialCardView
import com.google.android.material.textfield.TextInputEditText
import com.google.android.material.textfield.TextInputLayout
import java.math.BigDecimal
import java.math.RoundingMode

/**
 * Minimalist dark Material 3 design system and lightweight view builders.
 */
object Theme {
    val Bg = Color.parseColor("#0A0F1A")
    val Surface = Color.parseColor("#111827")
    val SurfaceAlt = Color.parseColor("#162033")
    val Border = Color.parseColor("#1F2937")
    val Primary = Color.parseColor("#38BDF8")
    val OnPrimary = Color.parseColor("#06131F")
    val TextPrimary = Color.parseColor("#F8FAFC")
    val TextSecondary = Color.parseColor("#94A3B8")
    val TextMuted = Color.parseColor("#64748B")
    val Success = Color.parseColor("#34D399")
    val Warning = Color.parseColor("#FBBF24")
    val Danger = Color.parseColor("#F87171")

    private val BaseUnit = BigDecimal("1000000000000")

    fun Context.dp(v: Int): Int = (v * resources.displayMetrics.density).toInt()

    fun formatRsria(baseUnits: Long): String {
        val bd = BigDecimal(baseUnits).divide(BaseUnit, 12, RoundingMode.DOWN)
        return "${bd.stripTrailingZeros().toPlainString()} RSRIA"
    }

    fun parseRsria(input: String): Long {
        val clean = input.trim().replace(",", ".")
        if (clean.isEmpty()) throw IllegalArgumentException("Amount is empty")
        val bd = BigDecimal(clean).multiply(BaseUnit)
        val valLong = bd.setScale(0, RoundingMode.UNNECESSARY).longValueExact()
        if (valLong <= 0L) throw IllegalArgumentException("Amount must be positive")
        return valLong
    }

    fun copyToClipboard(ctx: Context, label: String, text: String) {
        val cm = ctx.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        cm.setPrimaryClip(ClipData.newPlainText(label, text))
        Toast.makeText(ctx, "$label copied", Toast.LENGTH_SHORT).show()
    }

    fun sectionCard(ctx: Context, alt: Boolean = false): Pair<MaterialCardView, LinearLayout> {
        val card = MaterialCardView(ctx).apply {
            setCardBackgroundColor(if (alt) SurfaceAlt else Surface)
            radius = ctx.dp(16).toFloat()
            strokeWidth = ctx.dp(1)
            strokeColor = Border
            cardElevation = 0f
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { bottomMargin = ctx.dp(12) }
        }
        val box = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(16), ctx.dp(16), ctx.dp(16), ctx.dp(16))
        }
        card.addView(box)
        return card to box
    }

    fun heading(ctx: Context, text: String, sizeSp: Float = 16f): TextView = TextView(ctx).apply {
        this.text = text
        textSize = sizeSp
        setTextColor(TextPrimary)
        setTypeface(null, Typeface.BOLD)
        setPadding(0, 0, 0, ctx.dp(8))
    }

    fun caption(ctx: Context, text: String, color: Int = TextSecondary, sizeSp: Float = 13f): TextView =
        TextView(ctx).apply {
            this.text = text
            textSize = sizeSp
            setTextColor(color)
        }

    fun monoBadge(ctx: Context, text: String = ""): TextView = TextView(ctx).apply {
        this.text = text
        textSize = 12f
        typeface = Typeface.MONOSPACE
        setTextColor(TextSecondary)
        setBackgroundColor(Bg)
        setPadding(ctx.dp(10), ctx.dp(8), ctx.dp(10), ctx.dp(8))
    }

    fun inputField(
        ctx: Context,
        hint: String,
        initial: String = "",
        password: Boolean = false,
        numeric: Boolean = false,
        multiline: Boolean = false
    ): Pair<TextInputLayout, TextInputEditText> {
        val til = TextInputLayout(ctx).apply {
            this.hint = hint
            boxBackgroundMode = TextInputLayout.BOX_BACKGROUND_OUTLINE
            setBoxStrokeColorStateList(ColorStateList.valueOf(Border))
            defaultHintTextColor = ColorStateList.valueOf(TextSecondary)
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { bottomMargin = ctx.dp(10) }
        }
        val edit = TextInputEditText(til.context).apply {
            setText(initial)
            setTextColor(TextPrimary)
            textSize = 14f
            inputType = when {
                password -> InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
                numeric -> InputType.TYPE_CLASS_NUMBER or InputType.TYPE_NUMBER_FLAG_DECIMAL
                multiline -> InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_MULTI_LINE
                else -> InputType.TYPE_CLASS_TEXT
            }
            if (multiline) minLines = 2
        }
        til.addView(edit)
        return til to edit
    }

    fun primaryButton(ctx: Context, text: String, onClick: () -> Unit): MaterialButton =
        MaterialButton(ctx).apply {
            this.text = text
            isAllCaps = false
            setTextColor(OnPrimary)
            backgroundTintList = ColorStateList.valueOf(Primary)
            cornerRadius = ctx.dp(12)
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { topMargin = ctx.dp(4) }
            setOnClickListener { onClick() }
        }

    fun secondaryButton(ctx: Context, text: String, tint: Int = TextPrimary, onClick: () -> Unit): MaterialButton =
        MaterialButton(ctx, null, com.google.android.material.R.attr.materialButtonOutlinedStyle).apply {
            this.text = text
            isAllCaps = false
            setTextColor(tint)
            strokeColor = ColorStateList.valueOf(Border)
            cornerRadius = ctx.dp(12)
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { topMargin = ctx.dp(4) }
            setOnClickListener { onClick() }
        }

    fun rowButtons(ctx: Context, vararg buttons: View): LinearLayout = LinearLayout(ctx).apply {
        orientation = LinearLayout.HORIZONTAL
        buttons.forEachIndexed { idx, btn ->
            btn.layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                if (idx > 0) marginStart = ctx.dp(8)
                topMargin = ctx.dp(4)
            }
            addView(btn)
        }
    }
}
