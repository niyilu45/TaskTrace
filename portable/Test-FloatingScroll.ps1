$ErrorActionPreference='Stop'
$root=Split-Path $PSScriptRoot -Parent
$testRoot=Join-Path $root ('.local-build/floating-scroll/'+[Guid]::NewGuid().ToString('N'))
[void][IO.Directory]::CreateDirectory($testRoot)
# Real WinForms message dispatch on an isolated transparent host, without moving the desktop pointer.
$source=@'
using System;
using System.Drawing;
using System.Runtime.InteropServices;
using System.Windows.Forms;

internal sealed partial class TaskTreeSurface {
    internal void HoverForTest(Point p) {OnMouseMove(new MouseEventArgs(MouseButtons.None,0,p.X,p.Y,0));}
    internal void NewHandleForTest(){RecreateHandle();}
}
internal sealed class ScrollTests : Form {
    protected override bool ShowWithoutActivation {get{return true;}}
    [DllImport("user32.dll")] static extern IntPtr SendMessage(IntPtr window,int message,IntPtr w,IntPtr l);
    [DllImport("user32.dll")] static extern int GetScrollPos(IntPtr window,int bar);
    [DllImport("user32.dll")] static extern int SetScrollPos(IntPtr window,int bar,int position,bool redraw);
    const int Vertical=0x115,Horizontal=0x114,Wheel=0x20a,Tilt=0x20e;
    static int failures;
    static void Check(bool ok,string text) {if(!ok){Console.Error.WriteLine("FAIL "+text);failures++;}}
    static void Dispatch(TaskTreeSurface list,int msg,int command,int value) {
        SendMessage(list.Handle,msg,new IntPtr(command|(value<<16)),IntPtr.Zero);
        list.Update();
    }
    static void CheckView(TaskTreeSurface list,TaskTreeView model,string step) {
        Point offset=list.ScrollOffset;
        Check(GetScrollPos(list.Handle,1)==offset.Y && GetScrollPos(list.Handle,0)==offset.X,step+" native thumb != viewport "+offset);
        var p=new Point(22,list.ClientSize.Height/2);var row=list.NodeAt(p);
        Check(row!=null && list.NodeBounds(row).Top<=p.Y && list.NodeBounds(row).Bottom>p.Y,step+" hit test");
        if(row==null)return;
        var title=Rectangle.Intersect(list.TitleBounds(row),list.ClientRectangle);
        if(title.Width<8 || title.Height<7)return;
        using(var bitmap=new Bitmap(list.Width,list.Height)) {
            list.DrawToBitmap(bitmap,new Rectangle(Point.Empty,list.Size));
            int ink=0;
            for(int y=title.Top;y<title.Bottom;y++)for(int x=title.Left;x<title.Right;x++)if(bitmap.GetPixel(x,y).R<175)ink++;
            Check(ink>1,step+" missing title pixels for row "+row.Index);
        }
    }
    // Seed the native track position, then send only SB_THUMBTRACK. The paint
    // must already have happened before releasing the button or pumping events.
    static void Track(TaskTreeSurface list,TaskTreeView model,bool horizontal,params int[] positions) {
        int bar=horizontal?0:1,msg=horizontal?Horizontal:Vertical;
        int frames=0;
        PaintEventHandler paint=delegate{frames++;};
        list.Paint+=paint;
        foreach(int target in positions) {
            int before=frames;
            SetScrollPos(list.Handle,bar,target,false);
            SendMessage(list.Handle,msg,new IntPtr(5|(target<<16)),IntPtr.Zero);
            Check((horizontal?list.ScrollOffset.X:list.ScrollOffset.Y)==target,"live thumb at "+target+" actual "+list.ScrollOffset);
            Check(frames==before+1,"thumb must paint one frame before release at "+target);
            CheckView(list,model,"drag "+target);
        }
        var last=list.ScrollOffset;
        int final=frames;
        Dispatch(list,msg,4,positions[positions.Length-1]);
        Dispatch(list,msg,8,0);
        Check(list.ScrollOffset==last && frames==final,"thumb release jumped or repainted");
        list.Paint-=paint;
    }
    static void Exercise(TaskTreeSurface list,TaskTreeView model) {
        TreeNode hovered=null;list.HoverChanged=(node,p)=>hovered=node;
        var first=model.Nodes[0];list.HoverForTest(new Point(20,10));Check(hovered==first,"hover setup");
        int paints=0;list.Paint+=delegate{paints++;};
        var unit=SystemInformation.MouseWheelScrollDelta;
        Dispatch(list,Wheel,0,-unit/2);
        Check(list.ScrollOffset==Point.Empty && paints==0,"partial wheel delta should not redraw unchanged content");
        paints=0;Dispatch(list,Wheel,0,-unit/2);
        if(SystemInformation.MouseWheelScrollLines!=0) {
            Check(list.ScrollOffset.Y>0 && paints==1,"one wheel step must paint once, painted "+paints);
            Check(hovered!=first,"wheel left the old item tooltip active");
        }
        list.TestScrollTo(0,0);
        var before=list.CheckBounds(model.Nodes[1]);
        Dispatch(list,Tilt,0,unit);
        Check(list.ScrollOffset.X>0 && list.ScrollOffset.Y==0,"native horizontal wheel did not move right");
        Check(list.CheckBounds(model.Nodes[1])==before,"horizontal motion displaced short rows");
        Dispatch(list,Tilt,0,-unit);
        Check(list.ScrollOffset==Point.Empty,"native horizontal wheel failed to return");
        list.HoverForTest(new Point(20,10));
        Dispatch(list,Vertical,3,0);
        Check(hovered!=first && list.ScrollOffset.Y>0,"scrollbar kept stale tooltip or did not move");
        CheckView(list,model,"page down");
        Dispatch(list,Vertical,6,0);
        for(int i=0;i<24;i++) {
            Dispatch(list,Vertical,1,0);
            if(i%4==0)CheckView(list,model,"line "+i);
        }
        Track(list,model,false,300,1007,33001,65535,67002,400,13);
        Dispatch(list,Vertical,7,0);
        Check(list.ScrollOffset.Y==list.ContentExtent.Height-list.ClientSize.Height && list.ScrollOffset.Y>65535,"32-bit bottom position");
        CheckView(list,model,"bottom");
        var saved=list.ScrollOffset;list.NewHandleForTest();Application.DoEvents();list.Rebuild(true);
        Check(list.ScrollOffset==saved,"handle recreation lost scroll");
        CheckView(list,model,"recreate");
        Dispatch(list,Vertical,6,0);
        Track(list,model,true,8,52,100,27,12);
        Dispatch(list,Horizontal,7,0);
        int furthest=0;
        foreach(TreeNode node in model.Nodes) {
            var bounds=list.NodeBounds(node);
            if(bounds.Top>=list.ClientSize.Height)break;
            furthest=Math.Max(furthest,bounds.Right);
        }
        Check(furthest==list.ClientSize.Width && list.ScrollOffset.X>0,"longest visible title should align with the right edge");
        Dispatch(list,Horizontal,6,0);
        model.Nodes.Clear();model.SingleLinePaths=false;model.WrapNodeText=true;
        for(int i=0;i<50;i++)model.Nodes.Add(new TreeNode((i+1)+". [P7] "+(i%2==0?new string('W',70):"Short")+" "+i){Tag=(long)i+1});
        list.Rebuild(false);Application.DoEvents();list.Rebuild(true);
        Check(list.NodeBounds(model.Nodes[0]).Height>list.NodeBounds(model.Nodes[1]).Height,"variable row test setup");
        Track(list,model,false,15,59,140,310,9);
        for(int i=0;i<12;i++) {
            Dispatch(list,Wheel,0,-unit);
            CheckView(list,model,"wrap "+i);
        }
        list.TestScrollTo(0,249);
        var anchor=list.NodeAt(new Point(2,0));var top=list.NodeBounds(anchor).Top;
        model.Nodes.Insert(0,new TreeNode("0. [P3] "+new string('W',85)){Tag=8001L});
        list.Rebuild(true,keepTopRow:true);
        Check(list.NodeAt(new Point(2,0))==anchor && list.NodeBounds(anchor).Top==top,"sync insertion shifted the visible row");
        model.Nodes.RemoveAt(0);
        list.Rebuild(true,keepTopRow:true);
        Check(list.NodeAt(new Point(2,0))==anchor && list.NodeBounds(anchor).Top==top,"sync removal shifted the visible row");
        model.Nodes.Clear();list.Rebuild(true);Application.DoEvents();
        Check(list.ScrollOffset==Point.Empty && list.NodeAt(new Point(20,10))==null,"empty list did not reset");
    }
    [STAThread] static int Main() {
        try {
            Application.EnableVisualStyles();
            using(var host=new ScrollTests{Opacity=0,ShowInTaskbar=false,ClientSize=new Size(340,224)})
            using(var model=new TaskTreeView{ItemHeight=28,SingleLinePaths=true})
            using(var list=new TaskTreeSurface{Dock=DockStyle.Fill}) {
                for(int i=0;i<2500;i++)model.Nodes.Add(new TreeNode((i+1)+". [P7] "+(i%2==0?new string('W',65):"Short")+" "+i){Tag=(long)i+1});
                host.Controls.Add(list);list.Bind(model);host.Show();Application.DoEvents();list.Rebuild(true);list.Update();
                Exercise(list,model);
            }
            if(failures!=0)return 1;
            Console.WriteLine("PASS native scroll and wheel rendering, tooltip, hit tests, wrapped rows, 32-bit range, restored and empty views.");
            return 0;
        }catch(Exception error){Console.Error.WriteLine(error);return 2;}
    }
}
'@
$harness=Join-Path $testRoot 'ScrollTests.cs'
[IO.File]::WriteAllText($harness,$source,[Text.UTF8Encoding]::new($true))
$binary=Join-Path $testRoot 'ScrollTests.exe'
$sources=@(Get-ChildItem -LiteralPath $PSScriptRoot -Filter 'Floating*.cs' | ForEach-Object FullName)
$compiler=Join-Path $env:WINDIR 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
& $compiler /nologo /target:exe /platform:x64 /optimize+ /main:ScrollTests /reference:System.Windows.Forms.dll /reference:System.Drawing.dll /reference:System.Net.Http.dll /reference:System.Web.Extensions.dll /reference:System.Web.dll ('/out:'+$binary) @sources $harness
if($LASTEXITCODE){throw 'Scroll test compilation failed.'}
$out=Join-Path $testRoot 'results.txt';$err=Join-Path $testRoot 'errors.txt'
$process=Start-Process -FilePath $binary -WindowStyle Hidden -PassThru -RedirectStandardOutput $out -RedirectStandardError $err
$null=$process.Handle
if(!$process.WaitForExit(60000)){$process.Kill();throw 'Scroll tests timed out.'}
$process.WaitForExit();$process.Refresh()
Get-Content -LiteralPath $out
if($process.ExitCode -ne 0){Get-Content -LiteralPath $err;throw 'Scroll tests failed.'}
