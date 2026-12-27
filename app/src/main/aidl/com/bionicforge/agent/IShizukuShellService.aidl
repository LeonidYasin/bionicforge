package com.bionicforge.agent;

interface IShizukuShellService {
    String runCommand(String cmd, int timeoutSec);
    String installApk(String apkPath);
    void destroy();
}
