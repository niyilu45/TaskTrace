// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Diagnostics;
using System.Drawing;
using System.Security.Cryptography;
using System.Text;
using System.Threading.Tasks;

internal sealed partial class FloatingWindow {
    bool browserOpening;
    TimeSpan browserLaunchTimeout=TimeSpan.FromSeconds(20);
    Action<string> browserLauncher=StartSystemBrowser;

    static void StartSystemBrowser(string address) {
        using(var launched=Process.Start(new ProcessStartInfo(address){UseShellExecute=true,Verb="open"})) { }
    }
    async Task OpenFull() {
        if(browserOpening || closing)return;
        browserOpening=true;
        string previous=status.Text;
        Color previousColor=status.ForeColor;
        const string pending="正在打开网页界面…";
        status.Text=pending;
        try {await OpenBrowserPage("/");}
        catch(Exception error) {
            string message=error is OperationCanceledException || error is TimeoutException
                ?"打开网页界面超时，请稍后再次点击。悬浮窗仍可继续使用。"
                :error is System.ComponentModel.Win32Exception
                    ?"打开系统默认浏览器失败，请检查 Windows 默认浏览器设置。悬浮窗仍可继续使用。"
                    :"准备网页登录信息失败，请稍后重试。悬浮窗仍可继续使用。";
            Error(new Exception(message + "\r\nTaskTrace " + CurrentPackageVersion(), error));
            if(!selfTest && !closing && !IsDisposed)ShowErrorDetails();
        } finally {
            browserOpening=false;
            if(!closing && !IsDisposed && status.Text==pending){status.Text=previous;status.ForeColor=previousColor;}
        }
    }
    async Task OpenBrowserPage(string path) {
        string session=await PrepareBrowserSession();
        if(closing || IsDisposed)return;
        browserLauncher(BrowserAddress(path,session));
    }
    string BrowserAddress(string path,string session) {
        var origin=new Uri(url.TrimEnd('/')+"/");
        var page=new Uri(origin,path);
        if(!origin.IsLoopback || origin.Scheme!=Uri.UriSchemeHttp || !String.IsNullOrEmpty(origin.UserInfo)
            || page.GetLeftPart(UriPartial.Authority)!=origin.GetLeftPart(UriPartial.Authority)
            || !String.IsNullOrEmpty(page.Fragment))throw new InvalidOperationException("网页地址不是有效的本机工作区地址。");
        return page.AbsoluteUri+"#tasktrace-local="+Uri.EscapeDataString(session);
    }
    static string BrowserBase64Url(byte[] bytes) {return Convert.ToBase64String(bytes).TrimEnd('=').Replace('+','-').Replace('/','_');}
    async Task<string> PrepareBrowserSession() {
        var origin=new Uri(url.TrimEnd('/')+"/");
        if(!origin.IsLoopback || origin.Scheme!=Uri.UriSchemeHttp || !String.IsNullOrEmpty(origin.UserInfo))
            throw new InvalidOperationException("请从本机 TaskTrace 工作区打开网页界面。");
        // Use the running server's PKCE flow. Starting a second server here used
        // to run migrations against the live database and race with regular saves.
        // Each exchange creates its own refresh family, separate from the tray.
        using(var operation=new FloatingSaveOperation(this,browserLaunchTimeout)) {
            for(int attempt=0;;attempt++) {
                try {return await CreateBrowserSession(origin);}
                catch(FloatingApiException error) {
                    bool transient=error.Status==500 || error.Status==502 || error.Status==503 || error.Status==504;
                    if(!transient || attempt>=2) {
                        string phase = error.SessionRenewal ? "续期悬浮窗登录"
                            : error.Path == "/oauth/authorize" ? "生成网页登录授权" : "交换网页登录会话";
                        throw new InvalidOperationException("本机服务"+phase+"失败（HTTP "+error.Status+"，已尝试 "+(attempt+1)+" 次）。\r\n失败请求："+error.Method+" /api/v2"+error.Path+"\r\n服务端原因记录在数据目录的 server.log。",error);
                    }
                }
                // An exchange may have consumed its code before returning 500.
                // Restart PKCE with a new code; never replay a consumed code.
                await Task.Delay(150*(attempt+1),SaveCancellation);
            }
        }
    }
    async Task<string> CreateBrowserSession(Uri origin) {
            var random=new byte[32];
            using(var generator=RandomNumberGenerator.Create())generator.GetBytes(random);
            string verifier=BrowserBase64Url(random),challenge;
            using(var hash=SHA256.Create())challenge=BrowserBase64Url(hash.ComputeHash(Encoding.ASCII.GetBytes(verifier)));
            using(var generator=RandomNumberGenerator.Create())generator.GetBytes(random);
            string state=BrowserBase64Url(random),redirect=origin.AbsoluteUri;
            var authorization=await Api("POST","/oauth/authorize",new {response_type="code",client_id="tasktrace-desktop",redirect_uri=redirect,code_challenge=challenge,code_challenge_method="S256",state=state});
            if(String.IsNullOrWhiteSpace(BrowserField(authorization,"code")) || BrowserField(authorization,"state")!=state || BrowserField(authorization,"redirect_uri")!=redirect)
                throw new InvalidOperationException("本机服务未返回有效的网页登录授权，请重试。");
            var pair=await Api("POST","/oauth/token",new {grant_type="authorization_code",client_id="tasktrace-desktop",redirect_uri=redirect,code=BrowserField(authorization,"code"),code_verifier=verifier}, retry: false);
            string access=BrowserField(pair,"access_token"),renewal=BrowserField(pair,"refresh_token");
            if(String.IsNullOrWhiteSpace(access) || access.Split('.').Length!=3 || String.IsNullOrWhiteSpace(renewal))
                throw new InvalidOperationException("本机服务未返回有效的网页登录信息，请重试。");
            return json.Serialize(new {token=access,refresh_token=renewal});
    }
    async Task TestBrowserSession() {
        string desktopToken=token,desktopRefresh=refresh;
        string first=await PrepareBrowserSession(),second=await PrepareBrowserSession();
        var firstPair=ReadObject(first);var secondPair=ReadObject(second);
        if(first==second || (string)firstPair["refresh_token"]==(string)secondPair["refresh_token"] || (string)firstPair["refresh_token"]==desktopRefresh)
            throw new Exception("Browser refresh families are not independent");
        foreach(var pair in new[]{firstPair,secondPair})using(var request=new System.Net.Http.HttpRequestMessage(System.Net.Http.HttpMethod.Get,url+"/api/v2/projects")) {
            request.Headers.Authorization=new System.Net.Http.Headers.AuthenticationHeaderValue("Bearer",(string)pair["token"]);
            using(var response=await SendLocalRequest(http,request))if(!response.IsSuccessStatusCode)throw new Exception("Browser session failed");
        }
        if(token!=desktopToken || refresh!=desktopRefresh)throw new Exception("Opening browser changed desktop authentication");
        await Api("GET","/projects",null);
    }
    static string BrowserField(System.Collections.Generic.Dictionary<string,object> value,string name) {
        object field;return value!=null && value.TryGetValue(name,out field)?Convert.ToString(field):"";
    }
}