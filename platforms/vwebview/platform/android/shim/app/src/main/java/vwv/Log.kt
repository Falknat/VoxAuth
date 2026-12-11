package vwv

/** Журнал прокладки — logcat с меткой vwv. */
internal object Log {
    private const val TAG = "vwv"

    fun info(text: String) {
        android.util.Log.i(TAG, text)
    }

    fun warn(text: String) {
        android.util.Log.w(TAG, text)
    }

    fun error(text: String) {
        android.util.Log.e(TAG, text)
    }
}
