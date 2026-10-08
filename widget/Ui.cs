// Look of the widget: the SCADA dark theme, small rounded controls.
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Shapes;

namespace ScadaWidget
{
    static class Ui
    {
        public static readonly Brush Bg = Hex("#0b1017"), Panel = Hex("#111923"), Panel2 = Hex("#151f2b"), Tile = Hex("#1b2632"),
            Border = Hex("#243241"), Text = Hex("#e8eef5"), Muted = Hex("#8291a3"), Faint = Hex("#566474"),
            Green = Hex("#26d07c"), GreenBg = Hex("#12301f"), Red = Hex("#ff5364"), RedBg = Hex("#2a1418"),
            Blue = Hex("#4c9cff"), Orange = Hex("#ff9a3c"), Yellow = Hex("#f5bd4f");

        public static SolidColorBrush Hex(string h)
        {
            var b = new SolidColorBrush((Color)ColorConverter.ConvertFromString(h));
            b.Freeze();
            return b;
        }

        public static TextBlock T(string s, double size = 13, Brush color = null, FontWeight? w = null) =>
            new TextBlock { Text = s, FontSize = size, Foreground = color ?? Text, FontWeight = w ?? FontWeights.Normal, TextTrimming = TextTrimming.CharacterEllipsis };

        // flat rounded button
        public static Button Btn(string text, Brush fg = null, Brush bg = null, double size = 12)
        {
            var b = new Button { Content = text, Foreground = fg ?? Text, Background = bg ?? Tile, FontSize = size, Cursor = System.Windows.Input.Cursors.Hand, Padding = new Thickness(10, 4, 10, 4) };
            var tpl = new ControlTemplate(typeof(Button));
            var bd = new FrameworkElementFactory(typeof(System.Windows.Controls.Border));
            bd.SetValue(System.Windows.Controls.Border.CornerRadiusProperty, new CornerRadius(8));
            bd.SetBinding(System.Windows.Controls.Border.BackgroundProperty, new System.Windows.Data.Binding("Background") { RelativeSource = System.Windows.Data.RelativeSource.TemplatedParent });
            bd.SetValue(System.Windows.Controls.Border.BorderBrushProperty, Border);
            bd.SetValue(System.Windows.Controls.Border.BorderThicknessProperty, new Thickness(1));
            bd.SetBinding(System.Windows.Controls.Border.PaddingProperty, new System.Windows.Data.Binding("Padding") { RelativeSource = System.Windows.Data.RelativeSource.TemplatedParent });
            var cp = new FrameworkElementFactory(typeof(ContentPresenter));
            cp.SetValue(ContentPresenter.HorizontalAlignmentProperty, HorizontalAlignment.Center);
            cp.SetValue(ContentPresenter.VerticalAlignmentProperty, VerticalAlignment.Center);
            bd.AppendChild(cp);
            tpl.VisualTree = bd;
            var tr = new Trigger { Property = UIElement.IsEnabledProperty, Value = false };
            tr.Setters.Add(new Setter(UIElement.OpacityProperty, 0.4));
            tpl.Triggers.Add(tr);
            var hv = new Trigger { Property = UIElement.IsMouseOverProperty, Value = true };
            hv.Setters.Add(new Setter(UIElement.OpacityProperty, 0.85));
            tpl.Triggers.Add(hv);
            b.Template = tpl;
            return b;
        }

        public static System.Windows.Controls.Border Card(UIElement child, double pad = 10) => new System.Windows.Controls.Border
        {
            Background = Panel, BorderBrush = Border, BorderThickness = new Thickness(1), CornerRadius = new CornerRadius(12),
            Padding = new Thickness(pad), Child = child, Margin = new Thickness(0, 0, 0, 8)
        };

        // round on/off indicator like the SCADA tiles: green ring = on, grey = off, dashed red = no connection
        public static Ellipse Dot(bool on, bool available, double d = 12)
        {
            var e = new Ellipse { Width = d, Height = d, StrokeThickness = 2, VerticalAlignment = VerticalAlignment.Center };
            if (!available) { e.Stroke = Red; e.StrokeDashArray = new DoubleCollection { 2, 1.5 }; e.Fill = RedBg; }
            else if (on) { e.Stroke = Green; e.Fill = GreenBg; }
            else { e.Stroke = Faint; e.Fill = Tile; }
            return e;
        }

        public static TextBox Input(string text = "", double width = double.NaN) => new TextBox
        {
            Text = text, Width = width, Background = Panel2, Foreground = Text, BorderBrush = Border, CaretBrush = Text,
            Padding = new Thickness(6, 4, 6, 4), FontSize = 13
        };
    }
}
