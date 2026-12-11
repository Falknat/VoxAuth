# Имена компонентов пишет в манифест Go (vwebview/apk), а не эта сборка, —
# переименовывать их нельзя.
-keep class vwv.App { <init>(); }
-keep class vwv.Main { <init>(); }
-keep class vwv.Socket { <init>(); }
-keep class vwv.Boot { <init>(); }
-keep class vwv.Provider { <init>(); }
-keep class vwv.Vpn { <init>(); }

-keepclassmembers class vwv.Bridge {
    @android.webkit.JavascriptInterface <methods>;
}
