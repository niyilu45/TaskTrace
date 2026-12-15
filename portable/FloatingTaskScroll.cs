// SPDX-License-Identifier: AGPL-3.0-or-later
using System;
using System.Drawing;
using System.Runtime.InteropServices;
using System.Windows.Forms;

internal sealed partial class TaskTreeSurface {
    // The list paints variable-height rows and scrolls each title only as far as
    // its own end. Panel.AutoScroll's window-wide pixel copy cannot represent this.
    // Keep native thumbs, but use one position for painting and hit testing.
    const int BorderStyleBit=0x00800000,HorizontalStyle=0x00100000,VerticalStyle=0x00200000;
    const int HorizontalMessage=0x114,VerticalMessage=0x115,HorizontalWheel=0x20e;
    const int Range=1,Page=2,Position=4,DisableNoScroll=8,TrackPosition=16;
    const int ThumbPosition=4,ThumbTrack=5,EndScroll=8;
    [StructLayout(LayoutKind.Sequential)]
    struct ScrollInfo {
        internal int Size,Mask,Min,Max,PageSize,Pos,TrackPos;
    }
    [DllImport("user32.dll")] static extern int SetScrollInfo(IntPtr handle,int bar,ref ScrollInfo info,bool redraw);
    [DllImport("user32.dll")] static extern bool GetScrollInfo(IntPtr handle,int bar,ref ScrollInfo info);
    static readonly int ScrollInfoSize=Marshal.SizeOf(typeof(ScrollInfo));

    internal Size ContentExtent {get;private set;}
    internal Point ScrollOffset {get;private set;}
    bool hasHorizontal,hasVertical;
    int verticalWheelRemainder,horizontalWheelRemainder,visibleMaxX;
    int? lastScrollTick;
    internal bool Scrolling {get{return lastScrollTick.HasValue && unchecked((uint)(Environment.TickCount-lastScrollTick.Value))<250;}}
    protected override CreateParams CreateParams {
        get {
            var p=base.CreateParams;
            p.Style|=BorderStyleBit|(hasHorizontal?HorizontalStyle:0)|(hasVertical?VerticalStyle:0);
            return p;
        }
    }
    protected override void OnHandleCreated(EventArgs e) {
        base.OnHandleCreated(e);
        SetViewport(ScrollOffset,true);
        QueueRebuild();
    }
    // Find the first partially visible row without walking the whole task tree per frame.
    int FirstRowAt(int y) {
        int low=0,high=rows.Count;
        while(low<high) {
            int mid=low+(high-low)/2;
            if(rows[mid].Bounds.Bottom<=y)low=mid+1;else high=mid;
        }
        return low;
    }
    int VisibleHorizontalMaximum(int top) {
        if(!hasHorizontal)return 0;
        int bottom=top+ClientSize.Height,right=ClientSize.Width;
        for(int i=FirstRowAt(top);i<rows.Count && rows[i].Bounds.Top<bottom;i++)
            right=Math.Max(right,rows[i].Bounds.Right);
        return right-ClientSize.Width;
    }
    int RowHorizontalOffset(Row row) {return -Math.Min(ScrollOffset.X,Math.Max(0,row.Bounds.Right-ClientSize.Width));}
    Point RowPaintOffset(Row row) {return new Point(RowHorizontalOffset(row),-ScrollOffset.Y);}
    void SetBar(int bar,int viewport,int maximum,int position,bool disable) {
        var info=new ScrollInfo{Size=ScrollInfoSize,Mask=Range|Page|Position|(disable?DisableNoScroll:0),
            PageSize=Math.Max(1,viewport),Max=Math.Max(0,maximum+viewport-1),Pos=position};
        SetScrollInfo(Handle,bar,ref info,true);
    }
    void SetViewport(Point requested,bool layout) {
        if(layout && IsHandleCreated) {
            // Start with the unobstructed area so neither scrollbar keeps the other
            // alive when the list shrinks. A new bar can require the other one.
            int width=Width-2*SystemInformation.BorderSize.Width,height=Height-2*SystemInformation.BorderSize.Height;
            bool v=ContentExtent.Height>height;
            bool h=ContentExtent.Width>width-(v?SystemInformation.VerticalScrollBarWidth:0);
            v=v || ContentExtent.Height>height-(h?SystemInformation.HorizontalScrollBarHeight:0);
            if(h!=hasHorizontal || v!=hasVertical) {
                hasHorizontal=h;hasVertical=v;UpdateStyles();
            }
        }
        int maxY=Math.Max(0,ContentExtent.Height-ClientSize.Height);
        int y=Math.Min(maxY,Math.Max(0,requested.Y));
        int maxX=VisibleHorizontalMaximum(y);
        var next=new Point(Math.Min(maxX,Math.Max(0,requested.X)),y);
        var previous=ScrollOffset;
        ScrollOffset=next;
        if(IsHandleCreated) {
            if(hasVertical && (layout || next.Y!=previous.Y))SetBar(1,ClientSize.Height,maxY,next.Y,false);
            if(hasHorizontal && (layout || next.X!=previous.X || maxX!=visibleMaxX))SetBar(0,ClientSize.Width,maxX,next.X,true);
        }
        visibleMaxX=maxX;
        if(next==previous)return;
        CancelHover();
        Invalidate();
        // Win32 tracks the thumb inside a modal message loop. Paint this frame
        // now, even when the Windows "show contents while dragging" option is off.
        if(!layout && IsHandleCreated && Visible)Update();
    }
    void CancelHover() {
        if(hoverNode==null)return;
        hoverNode=null;
        if(HoverChanged!=null)HoverChanged(null,Point.Empty);
    }
    void SetScrollOffset(int x,int y) {SetViewport(new Point(x,y),false);}
    int LineStep {get{return Math.Max(18,model==null?28:model.ItemHeight);}}
    void ScrollBarCommand(bool horizontal,int command,int thumb) {
        if(command==EndScroll)return;
        int value=horizontal?ScrollOffset.X:ScrollOffset.Y;
        int page=horizontal?ClientSize.Width:ClientSize.Height;
        switch(command) {
            case 0:value-=LineStep;break;
            case 1:value+=LineStep;break;
            case 2:value-=page;break;
            case 3:value+=page;break;
            case ThumbPosition:case ThumbTrack:value=thumb;break;
            case 6:value=0;break;
            case 7:value=Int32.MaxValue;break;
            default:return;
        }
        lastScrollTick=Environment.TickCount;
        if(horizontal)SetScrollOffset(value,ScrollOffset.Y);else SetScrollOffset(ScrollOffset.X,value);
    }
    protected override void WndProc(ref Message message) {
        if((message.Msg==VerticalMessage || message.Msg==HorizontalMessage) && message.LParam==IntPtr.Zero) {
            bool horizontal=message.Msg==HorizontalMessage;
            int data=unchecked((int)message.WParam.ToInt64()),command=data&0xffff,thumb=(data>>16)&0xffff;
            if(command==ThumbTrack || command==ThumbPosition) {
                // HIWORD truncates positions on long lists. Read the live 32-bit thumb.
                var info=new ScrollInfo{Size=ScrollInfoSize,Mask=TrackPosition};
                if(GetScrollInfo(Handle,horizontal?0:1,ref info))thumb=info.TrackPos;
            }
            ScrollBarCommand(horizontal,command,thumb);
            message.Result=IntPtr.Zero;return;
        }
        if(message.Msg==HorizontalWheel) {
            ScrollByWheel(-unchecked((short)(message.WParam.ToInt64()>>16)),true);
            message.Result=IntPtr.Zero;return;
        }
        base.WndProc(ref message);
    }
    void ScrollByWheel(int delta,bool horizontal) {
        int remainder=(horizontal?horizontalWheelRemainder:verticalWheelRemainder)+delta;
        int notches=remainder/SystemInformation.MouseWheelScrollDelta;
        remainder%=SystemInformation.MouseWheelScrollDelta;
        if(horizontal)horizontalWheelRemainder=remainder;else verticalWheelRemainder=remainder;
        int lines=SystemInformation.MouseWheelScrollLines;
        if(notches==0 || lines==0)return;
        int step=lines<0?(horizontal?ClientSize.Width:ClientSize.Height):LineStep*lines;
        lastScrollTick=Environment.TickCount;
        var p=ScrollOffset;
        if(horizontal)p.X-=notches*step;else p.Y-=notches*step;
        SetViewport(p,false);
    }
    protected override void OnMouseWheel(MouseEventArgs e) {
        var handled=e as HandledMouseEventArgs;
        if(handled!=null)handled.Handled=true;
        ScrollByWheel(e.Delta,(ModifierKeys&Keys.Shift)==Keys.Shift || (!hasVertical && hasHorizontal));
    }
}
