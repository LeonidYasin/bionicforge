# Keep JS bridge interface methods
-keepclassmembers class com.bionicforge.agent.MainActivity$BionicAndroidBridge {
    @android.webkit.JavascriptInterface <methods>;
}
