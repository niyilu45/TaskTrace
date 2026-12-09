param([string]$OutputDirectory='.local-build/floating-browser-tests')
$ErrorActionPreference='Stop'
$repoRoot=Split-Path $PSScriptRoot -Parent
$testRoot=[IO.Path]::GetFullPath((Join-Path $repoRoot $OutputDirectory))
$allowed=[IO.Path]::GetFullPath((Join-Path $repoRoot '.local-build')).TrimEnd('\')+'\'
if(!$testRoot.StartsWith($allowed,[StringComparison]::OrdinalIgnoreCase)){throw 'Browser tests must remain under .local-build.'}
$testRoot=Join-Path $testRoot ([Guid]::NewGuid().ToString('N')+' program [copy]')
[void][IO.Directory]::CreateDirectory($testRoot)
# Compile and exercise the production flow. No real browser, user database,
# session files, shell launch, Windows default settings or clipboard is accessed.
$source=@"
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Net;
using System.Net.Http;
using System.Security.Cryptography;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows.Forms;

sealed class BrowserHttp : HttpMessageHandler {
    readonly JavaScriptSerializer json=new JavaScriptSerializer();
    readonly Dictionary<string,string> challenges=new Dictionary<string,string>();
    internal int Authorizations,Exchanges,Renewals,AuthorizeFailures,ExchangeFailures;
    internal bool DenyAuthorize;
    internal int ExpiredAuthorizations,RenewalFailures;
    internal bool DenyRenewal,BadRenewal,RejectExchange;
    internal bool RejectDesktop,Hang,BadState,BadPair,FailExchange;
    internal TaskCompletionSource<bool> Hold,AuthorizeStarted;
    HttpResponseMessage Reply(object value,HttpStatusCode code=HttpStatusCode.OK){return new HttpResponseMessage(code){Content=new StringContent(json.Serialize(value),Encoding.UTF8,"application/json")};}
    protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request,CancellationToken cancellation) {
        var body=json.Deserialize<Dictionary<string,object>>(await request.Content.ReadAsStringAsync());
        if(request.Method!=HttpMethod.Post)throw new Exception("Unexpected browser method");
        switch(request.RequestUri.AbsolutePath) {
            case "/api/v2/oauth/authorize":
                if(ExpiredAuthorizations>0){ExpiredAuthorizations--;return Reply(new {},HttpStatusCode.Unauthorized);}
                if(RejectDesktop){RejectDesktop=false;return Reply(new {},HttpStatusCode.Unauthorized);}
                Authorizations++;
                if(AuthorizeFailures>0){AuthorizeFailures--;return Reply(new {detail="unexpected error occurred"},HttpStatusCode.InternalServerError);}
                if(DenyAuthorize)return Reply(new {detail="forbidden"},HttpStatusCode.Forbidden);
                if(AuthorizeStarted!=null){AuthorizeStarted.TrySetResult(true);AuthorizeStarted=null;}
                if(Hang)await Task.Delay(Timeout.Infinite,cancellation);
                if(Hold!=null){var wait=Hold;Hold=null;await wait.Task;}
                Check((string)body["response_type"]=="code" && (string)body["code_challenge_method"]=="S256","Missing PKCE authorization");
                Check((string)body["client_id"]=="tasktrace-desktop","Wrong client");
                string code="code-"+Authorizations;challenges[code]=(string)body["code_challenge"];
                return Reply(new {code=code,state=BadState?"wrong-state":body["state"],redirect_uri=body["redirect_uri"]});
            case "/api/v2/oauth/token":
                if((string)body["grant_type"]=="refresh_token") {
                    string supplied=(string)body["refresh_token"];
                    Check(supplied=="desktop-refresh" || supplied=="renewed-desktop-refresh","Browser reused a browser refresh token");
                    Renewals++;
                    if(RenewalFailures>0){RenewalFailures--;return Reply(new {detail="fixture renewal unavailable"},HttpStatusCode.ServiceUnavailable);}
                    if(DenyRenewal)return Reply(new {detail="Expired"},HttpStatusCode.Unauthorized);
                    if(BadRenewal)return Reply(new {access_token="missing-refresh"});
                    return Reply(new {access_token="fixture.renewed.desktop",refresh_token="renewed-desktop-refresh"});
                }
                Exchanges++;
                if(RejectExchange)return Reply(new {detail="Rejected authorization grant"},HttpStatusCode.Unauthorized);
                if(FailExchange)return Reply(new {detail="fixture service unavailable"},HttpStatusCode.ServiceUnavailable);
                Check((string)body["grant_type"]=="authorization_code","Browser rotated desktop refresh token");
                string verifier=(string)body["code_verifier"],challenge;
                using(var hash=SHA256.Create())challenge=Convert.ToBase64String(hash.ComputeHash(Encoding.ASCII.GetBytes(verifier))).TrimEnd('=').Replace('+','-').Replace('/','_');
                Check(verifier.Length==43 && challenge==challenges[(string)body["code"]],"PKCE verifier mismatch");
                challenges.Remove((string)body["code"]);
                if(ExchangeFailures>0){ExchangeFailures--;return Reply(new {detail="unexpected error occurred"},HttpStatusCode.InternalServerError);}
                return BadPair?Reply(new {access_token="invalid"}):Reply(new {access_token="browser."+Exchanges+".signature",refresh_token="browser-refresh-"+Exchanges});
            default: throw new Exception("Browser launch issued an unrelated/undo request: "+request.RequestUri.AbsolutePath);
        }
    }
    static void Check(bool value,string message){if(!value)throw new Exception(message);}
}
internal sealed partial class FloatingWindow {
    FloatingWindow(string isolatedDirectory,BrowserHttp fake) {
        root=data=isolatedDirectory;url="http://127.0.0.1:1";selfTest=true;
        http.Dispose();http=new HttpClient(fake){Timeout=Timeout.InfiniteTimeSpan};token="desktop-token";refresh="desktop-refresh";
        Opacity=0;ShowInTaskbar=false;TopMost=false;Font=SystemFonts.MessageBoxFont;
        Bounds=new Rectangle(-20000,-20000,400,300);status.Text="事项原有状态";
    }
    static void CheckBrowser(bool value,string message){if(!value)throw new Exception(message);}
    internal static async Task RunBrowserTests(string isolatedDirectory) {
        var fake=new BrowserHttp();
        using(var window=new FloatingWindow(isolatedDirectory,fake)) {
            var launched=new List<string>();window.browserLauncher=address=>launched.Add(address);
            await window.OpenFull();
            CheckBrowser(launched.Count==1 && fake.Authorizations==1 && fake.Exchanges==1,"Homepage launch did not use the live server");
            CheckBrowser(window.token=="desktop-token" && window.refresh=="desktop-refresh","Opening browser changed desktop credentials");
            CheckBrowser(window.status.Text=="事项原有状态" && !window.busy && !window.browserOpening,"Launch retained loading/busy state");
            string payload=Uri.UnescapeDataString(new Uri(launched[0]).Fragment.Substring("#tasktrace-local=".Length));
            var pair=window.ReadObject(payload);
            CheckBrowser((string)pair["token"]=="browser.1.signature" && (string)pair["refresh_token"]=="browser-refresh-1","Malformed browser login payload");
            await window.OpenFull();await window.OpenBrowserPage("/tasks/42/markdown");
            CheckBrowser(launched.Count==3 && launched[0]!=launched[1] && new Uri(launched[2]).AbsolutePath=="/tasks/42/markdown","Browser launches shared credentials or lost preview route");
            CheckBrowser(!File.Exists(Path.Combine(isolatedDirectory,"browser-session.json")) && !File.Exists(Path.Combine(isolatedDirectory,"local-user-id.txt")),"Browser launch required/created legacy session files");
            Console.WriteLine("PASS tray/full-window home, independent browser refresh families, Markdown preview and no CLI/database/session-file dependency.");
            var hold=new TaskCompletionSource<bool>();fake.Hold=hold;var started=new TaskCompletionSource<bool>();fake.AuthorizeStarted=started;
            int before=launched.Count,requests=fake.Authorizations;window.busy=true;
            var opening=window.OpenFull();await started.Task;await window.OpenFull();
            CheckBrowser(window.browserOpening && fake.Authorizations==requests+1 && launched.Count==before && window.busy,"Rapid clicks duplicated launch or changed active editor state");
            int ticks=0;using(var timer=new System.Windows.Forms.Timer{Interval=10}){timer.Tick+=delegate{ticks++;};timer.Start();await Task.Delay(80);CheckBrowser(ticks>0,"Browser launch blocked the UI thread");}
            hold.SetResult(true);await opening;
            CheckBrowser(launched.Count==before+1 && window.busy && !window.browserOpening,"Queued launch did not finish once or changed editor busy state");window.busy=false;
            Console.WriteLine("PASS repeated-click protection and responsive UI while another editor is busy.");
            fake.RejectDesktop=true;await window.OpenFull();
            CheckBrowser(fake.Renewals==1 && window.token=="fixture.renewed.desktop" && window.refresh=="renewed-desktop-refresh","Expired desktop token was not refreshed before browser authorization");
            Console.WriteLine("PASS expired desktop authentication refresh followed by a separate browser session.");
            before=launched.Count;int renewals=fake.Renewals;
            fake.ExpiredAuthorizations=2;fake.RenewalFailures=1;
            await window.OpenFull();
            CheckBrowser(launched.Count==before+1 && fake.Renewals==renewals+2,"Temporary refresh endpoint failure was treated as permanent instead of recovering browser launch");
            before=launched.Count;renewals=fake.Renewals;
            fake.ExpiredAuthorizations=3;fake.RenewalFailures=3;
            await window.OpenFull();
            CheckBrowser(launched.Count==before && fake.Renewals==renewals+3 && window.lastError.Contains("HTTP 503") && window.lastError.Contains("续期悬浮窗登录") && window.lastError.Contains("/api/v2/oauth/token"),"Persistent refresh failure lacked phase, HTTP and path");
            renewals=fake.Renewals;fake.ExpiredAuthorizations=1;fake.DenyRenewal=true;
            await window.OpenFull();fake.DenyRenewal=false;
            CheckBrowser(launched.Count==before && fake.Renewals==renewals+1 && window.lastError.Contains("HTTP 401") && window.lastError.Contains("重新启动"),"Actual expired refresh token must not be retried");
            string accessBefore=window.token,refreshBefore=window.refresh;
            fake.ExpiredAuthorizations=1;fake.BadRenewal=true;
            await window.OpenFull();fake.BadRenewal=false;
            CheckBrowser(launched.Count==before && window.token==accessBefore && window.refresh==refreshBefore,"Partial renewal response damaged local credentials");
            renewals=fake.Renewals;fake.RejectExchange=true;
            await window.OpenFull();fake.RejectExchange=false;
            CheckBrowser(launched.Count==before && fake.Renewals==renewals && window.lastError.Contains("HTTP 401"),"An invalid browser grant tried to renew the desktop session");
            Console.WriteLine("PASS transient and permanent desktop renewal failures, atomic credentials and rejected browser grant isolation.");
            before=launched.Count;requests=fake.Authorizations;fake.AuthorizeFailures=1;
            await window.OpenFull();CheckBrowser(launched.Count==before+1 && fake.Authorizations==requests+2,"A transient authorize 500 did not recover once");
            before=launched.Count;requests=fake.Authorizations;int exchanges=fake.Exchanges;fake.ExchangeFailures=1;
            await window.OpenFull();CheckBrowser(launched.Count==before+1 && fake.Authorizations==requests+2 && fake.Exchanges==exchanges+2,"An exchange 500 reused the consumed code instead of restarting PKCE");
            before=launched.Count;requests=fake.Authorizations;fake.DenyAuthorize=true;
            await window.OpenFull();CheckBrowser(launched.Count==before && fake.Authorizations==requests+1 && window.lastError.Contains("HTTP 403") && window.lastError.Contains("/api/v2/oauth/authorize"),"Permission failure was retried or lost its HTTP diagnostic");fake.DenyAuthorize=false;
            Console.WriteLine("PASS transient authorize/exchange 500 recovery, fresh codes after consumption, no retry on permission denial and endpoint/status diagnostics.");
            fake.BadState=true;before=launched.Count;await window.OpenFull();CheckBrowser(launched.Count==before && !window.browserOpening && window.lastError.Contains("授权"),"Invalid authorization launched a browser or retained busy state");fake.BadState=false;
            fake.BadPair=true;await window.OpenFull();CheckBrowser(launched.Count==before && window.lastError.Contains("登录信息"),"Invalid token response launched a browser");fake.BadPair=false;
            fake.FailExchange=true;await window.OpenFull();CheckBrowser(launched.Count==before && window.lastError.Contains("fixture service unavailable"),"Exchange failure launched an unauthenticated browser");fake.FailExchange=false;
            CheckBrowser(window.lastError.Contains("HTTP 503") && window.lastError.Contains("已尝试 3 次") && window.lastError.Contains("/api/v2/oauth/token"),"Persistent service failure lacked bounded attempt/status/path details");
            fake.Hang=true;window.browserLaunchTimeout=TimeSpan.FromMilliseconds(120);var clock=Stopwatch.StartNew();await window.OpenFull();
            CheckBrowser(clock.Elapsed<TimeSpan.FromSeconds(3) && !window.browserOpening && window.lastError.Contains("超时"),"Unresponsive service left browser launch stuck");fake.Hang=false;window.browserLaunchTimeout=TimeSpan.FromSeconds(20);
            await window.OpenFull();CheckBrowser(launched.Count==before+1,"Browser launch could not retry after failure/timeout");
            Console.WriteLine("PASS malformed replies, server failure and total timeout retain a usable window and support retry.");
            window.browserLauncher=address=>{throw new System.ComponentModel.Win32Exception(1155,"No browser "+address);};
            await window.OpenFull();CheckBrowser(window.lastError.Contains("1155") && window.lastError.Contains("默认浏览器") && !window.lastError.Contains("browser-refresh-") && !window.browserOpening,"Browser association failure was not diagnosed/redacted");
            bool rejected=false;try{window.BrowserAddress("http://example.invalid/",payload);}catch(InvalidOperationException){rejected=true;}CheckBrowser(rejected,"Session could be sent outside the local origin");
            window.browserLauncher=address=>launched.Add(address);window.closing=true;before=launched.Count;await window.OpenFull();CheckBrowser(launched.Count==before,"Closing window launched a browser");
            Console.WriteLine("PASS default-browser diagnostics, credential redaction, same-origin paths and closing-window guard.");
        }
    }
}
static class BrowserTests {
    [STAThread] static int Main(){int code=0;Application.EnableVisualStyles();using(var host=new Form{Opacity=0,ShowInTaskbar=false,Bounds=new Rectangle(-20000,-20000,100,100)}){host.Shown+=async delegate{try{await FloatingWindow.RunBrowserTests(AppDomain.CurrentDomain.BaseDirectory);}catch(Exception error){code=1;Console.Error.WriteLine(error);}finally{host.Close();}};Application.Run(host);}return code;}
}
"@
$harness=Join-Path $testRoot 'BrowserTests.cs'
[IO.File]::WriteAllText($harness,$source,(New-Object Text.UTF8Encoding($false)))
$compiler=Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
$binary=Join-Path $testRoot 'BrowserTests.exe'
$sources=@(Get-ChildItem -LiteralPath $PSScriptRoot -Filter 'Floating*.cs' -File | ForEach-Object FullName)
& $compiler /nologo /target:exe /platform:x64 /optimize+ /main:BrowserTests /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Net.Http.dll /reference:System.Web.Extensions.dll ('/out:'+$binary) @sources $harness
if($LASTEXITCODE -ne 0){throw 'Browser test compilation failed.'}
$stdout=Join-Path $testRoot 'results.txt';$stderr=Join-Path $testRoot 'errors.txt'
$start=New-Object Diagnostics.ProcessStartInfo
$start.FileName=$binary;$start.WorkingDirectory=$testRoot;$start.UseShellExecute=$false;$start.CreateNoWindow=$true
$start.RedirectStandardOutput=$true;$start.RedirectStandardError=$true
$process=[Diagnostics.Process]::Start($start)
$readOutput=$process.StandardOutput.ReadToEndAsync();$readError=$process.StandardError.ReadToEndAsync()
try {
    if(!$process.WaitForExit(45000)){$process.Kill();throw 'Browser tests timed out.'}
    $output=$readOutput.GetAwaiter().GetResult();$errors=$readError.GetAwaiter().GetResult()
    [IO.File]::WriteAllText($stdout,$output);[IO.File]::WriteAllText($stderr,$errors)
    Write-Output $output
    if($process.ExitCode -ne 0 -or $errors){throw ('Browser tests failed: '+$errors)}
}finally{$process.Dispose()}
Write-Output ('Results: '+$testRoot)