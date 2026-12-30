import java.awt.Color;
import java.awt.Dimension;
import java.awt.Point;
import java.awt.Rectangle;
import java.awt.image.BufferedImage;
import java.io.FileOutputStream;
import org.freehep.graphicsio.emf.EMFOutputStream;
import org.freehep.graphicsio.emf.EMFHandleManager;
import org.freehep.graphicsio.emf.gdi.*;

class Chart {
    public static void main(String[] args) throws Exception {
        var box=new Rectangle(0,0,640,480);
        try (var stream = new FileOutputStream(args[0]);
             var out = new EMFOutputStream(stream, box, new EMFHandleManager(),
                "DRE", "Chart", new Dimension(1280,960))) {
            int n=Integer.parseInt(args[1]);
            for(int i=0;i<n;i++){
                out.writeTag(new EMFRectangle(new Rectangle(14+i%40,42,225,97)));
                out.writeTag(new Ellipse(new Rectangle(183,87+i%40,16,25)));
                out.writeTag(new MoveToEx(new Point(4,4)));
                out.writeTag(new LineTo(new Point(231,241)));
                out.writeTag(new Polyline16(box,3,new Point[]{new Point(15,31),new Point(23,47),new Point(184,196)}));
            }
            if(n>1){
                out.writeTag(new GDIComment("independent control"));
                var txt = new TextW(new Point(27,35),"test",0,box,new int[]{10,10,10,10});
                out.writeTag(new ExtTextOutW(box,1,1,1,txt));
                var img = new BufferedImage(20,10,BufferedImage.TYPE_INT_RGB);
                out.writeTag(new StretchDIBits(box,50,40,20,10,img,Color.WHITE));
            }
            out.writeTag(new EOF());
        }
    }
}
