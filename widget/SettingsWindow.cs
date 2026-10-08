// Widget settings: SCADA address and sign-in (the user types the password; only a widget token is kept),
// location → sections / zones to control, look and autostart.
using System;
using System.Collections.Generic;
using System.Linq;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;

namespace ScadaWidget
{
    public class SettingsWindow : Window
    {
        readonly WidgetSettings cfg;
        readonly bool demo;
        readonly TextBox server, user;
        readonly PasswordBox pass = new PasswordBox { Background = Ui.Panel2, Foreground = Ui.Text, BorderBrush = Ui.Border, Padding = new Thickness(6, 4, 6, 4), FontSize = 13 };
        readonly TextBlock authState = Ui.T("", 12, Ui.Muted);
        readonly ComboBox locBox = new ComboBox { FontSize = 13, Margin = new Thickness(0, 4, 0, 0) };
        readonly StackPanel picks = new StackPanel();
        readonly CheckBox showDev, topmost, autostart;
        readonly StackPanel loginRow;
        List<WLocation> tree = new List<WLocation>();
        readonly Dictionary<string, CheckBox> checks = new Dictionary<string, CheckBox>(); // Pick.Key -> box
        readonly Dictionary<string, CheckBox> sleeps = new Dictionary<string, CheckBox>(); // Pick.Key -> «выкл. при сне»
        public event Action Saved;

        public SettingsWindow(WidgetSettings cfg, bool demo)
        {
            this.cfg = cfg;
            this.demo = demo;
            Title = "Виджет ROBSTOR SCADA — настройки";
            Width = 480;
            SizeToContent = SizeToContent.Height;
            MaxHeight = SystemParameters.WorkArea.Height - 40;
            ResizeMode = ResizeMode.NoResize;
            WindowStartupLocation = WindowStartupLocation.CenterScreen;
            Background = Ui.Bg;
            Foreground = Ui.Text;
            FontFamily = new FontFamily("Segoe UI");

            var root = new StackPanel { Margin = new Thickness(16) };

            // 1. connection
            root.Children.Add(Head("1. Подключение к SCADA"));
            server = Ui.Input(cfg.Server);
            root.Children.Add(Label("Адрес SCADA"));
            root.Children.Add(server);
            user = Ui.Input(cfg.User);
            loginRow = new StackPanel();
            loginRow.Children.Add(Label("Логин SCADA"));
            loginRow.Children.Add(user);
            loginRow.Children.Add(Label("Пароль (не сохраняется — виджет получает свой ключ доступа)"));
            loginRow.Children.Add(pass);
            var connect = Ui.Btn("Подключить", Ui.Text, Ui.Blue, 13);
            connect.Margin = new Thickness(0, 8, 0, 0);
            connect.HorizontalAlignment = HorizontalAlignment.Left;
            connect.Click += async (s, e) => await Connect();
            loginRow.Children.Add(connect);
            root.Children.Add(loginRow);
            var authLine = new DockPanel { Margin = new Thickness(0, 8, 0, 0) };
            var logout = Ui.Btn("Отключить", Ui.Red, Ui.Tile, 12);
            logout.Click += (s, e) => { cfg.Token = null; tree.Clear(); UpdateAuth(); FillLocations(); };
            DockPanel.SetDock(logout, Dock.Right);
            authLine.Children.Add(logout);
            authLine.Children.Add(authState);
            root.Children.Add(authLine);

            // 2. what to control
            root.Children.Add(Head("2. Локация и разделы"));
            root.Children.Add(Label("Локация"));
            root.Children.Add(locBox);
            locBox.SelectionChanged += (s, e) => FillPicks();
            root.Children.Add(Label("Отметьте разделы целиком или отдельные зоны внутри них — каждая отметка станет карточкой виджета"));
            root.Children.Add(new ScrollViewer { Content = picks, MaxHeight = 300, VerticalScrollBarVisibility = ScrollBarVisibility.Auto });

            // 3. look
            root.Children.Add(Head("3. Вид"));
            showDev = Check("Показывать приборы в карточках (нажатие — вкл/выкл)", cfg.ShowDevices);
            topmost = Check("Поверх всех окон", cfg.Topmost);
            autostart = Check("Запускать вместе с Windows", demo ? true : WidgetSettings.Autostart);
            var leaseHint = new TextBlock { Text = "«выкл. при сне»: виджет выключает отмеченное перед сном, выключением или выходом из Windows. " +
                "Страховка: если этот ПК не выходит на связь " + cfg.LeaseMin + " мин (уснул без сети, завис), SCADA выключит отмеченное сама. " +
                "Закрытие виджета через «Выход» ничего не выключает.", Foreground = Ui.Muted, FontSize = 11, TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 6, 0, 0) };
            root.Children.Add(showDev);
            root.Children.Add(topmost);
            root.Children.Add(autostart);
            root.Children.Add(leaseHint);

            var save = Ui.Btn("Сохранить", Ui.Text, Ui.Blue, 14);
            save.Margin = new Thickness(0, 14, 0, 0);
            save.Padding = new Thickness(18, 6, 18, 6);
            save.HorizontalAlignment = HorizontalAlignment.Right;
            save.Click += (s, e) => Save();
            root.Children.Add(save);

            Content = new ScrollViewer { Content = root, VerticalScrollBarVisibility = ScrollBarVisibility.Auto };
            UpdateAuth();
            Loaded += async (s, e) => await LoadTree();
        }

        static TextBlock Head(string s) => new TextBlock { Text = s, FontSize = 15, FontWeight = FontWeights.SemiBold, Foreground = Ui.Text, Margin = new Thickness(0, 14, 0, 4) };
        static TextBlock Label(string s) => new TextBlock { Text = s, FontSize = 11.5, Foreground = Ui.Muted, Margin = new Thickness(0, 8, 0, 3), TextWrapping = TextWrapping.Wrap };
        static CheckBox Check(string s, bool v) => new CheckBox { Content = s, IsChecked = v, Foreground = Ui.Text, Margin = new Thickness(0, 4, 0, 2), FontSize = 13 };

        bool Connected => demo || cfg.Token != null;

        void UpdateAuth()
        {
            loginRow.Visibility = Connected ? Visibility.Collapsed : Visibility.Visible;
            authState.Text = Connected ? "✓ Подключено: " + (demo ? "demo" : cfg.User) : "Не подключено";
            authState.Foreground = Connected ? Ui.Green : Ui.Muted;
            ((FrameworkElement)authState.Parent).Visibility = Visibility.Visible;
            foreach (var c in ((DockPanel)authState.Parent).Children.OfType<Button>()) c.Visibility = Connected && !demo ? Visibility.Visible : Visibility.Collapsed;
        }

        async Task Connect()
        {
            try
            {
                authState.Text = "Подключение…";
                cfg.Server = server.Text.Trim();
                cfg.User = user.Text.Trim();
                cfg.Token = await Api.Login(cfg.Server, cfg.User, pass.Password);
                pass.Clear();
                UpdateAuth();
                await LoadTree();
            }
            catch (ApiException e) { authState.Text = e.Message; authState.Foreground = Ui.Red; }
        }

        async Task LoadTree()
        {
            if (!Connected) { FillLocations(); return; }
            try { tree = demo ? Demo.Tree() : await Api.Tree(cfg.Server, cfg.Token); }
            catch (ApiException e)
            {
                if (e.Status == 401) { cfg.Token = null; UpdateAuth(); }
                authState.Text = e.Message;
                authState.Foreground = Ui.Red;
            }
            FillLocations();
        }

        void FillLocations()
        {
            locBox.Items.Clear();
            foreach (var l in tree) locBox.Items.Add(new ComboBoxItem { Content = l.Floor + " · " + l.Name, Tag = l.Id });
            var sel = locBox.Items.Cast<ComboBoxItem>().FirstOrDefault(i => (string)i.Tag == cfg.Location) ?? locBox.Items.Cast<ComboBoxItem>().FirstOrDefault();
            locBox.SelectedItem = sel;
            FillPicks();
        }

        void FillPicks()
        {
            picks.Children.Clear();
            checks.Clear();
            sleeps.Clear();
            var loc = tree.FirstOrDefault(l => l.Id == (string)(locBox.SelectedItem as ComboBoxItem)?.Tag);
            if (loc == null) { picks.Children.Add(Ui.T(Connected ? "Нет доступных разделов" : "Сначала подключитесь", 12, Ui.Muted)); return; }
            var chosen = new HashSet<string>(cfg.Picks.Select(p => p.Key));
            var asleep = new HashSet<string>(cfg.Picks.Where(p => p.OffOnSleep).Select(p => p.Key));
            // a card checkbox + «выкл. при сне» on the right (enabled only for a chosen card)
            void Add(CheckBox main, string key)
            {
                var sl = new CheckBox { Content = "выкл. при сне", IsChecked = asleep.Contains(key), Foreground = Ui.Muted, FontSize = 11.5,
                    VerticalAlignment = VerticalAlignment.Center, IsEnabled = main.IsChecked == true,
                    ToolTip = "Когда этот ПК уходит в сон, выключается или пользователь выходит — виджет выключает всё в этой карточке" };
                main.Checked += (o, e) => sl.IsEnabled = true;
                main.Unchecked += (o, e) => { sl.IsEnabled = false; sl.IsChecked = false; };
                sleeps[key] = sl;
                var row = new DockPanel { Margin = main.Margin };
                main.Margin = new Thickness(0);
                DockPanel.SetDock(sl, Dock.Right);
                row.Children.Add(sl);
                row.Children.Add(main);
                picks.Children.Add(row);
            }
            foreach (var s in loc.Segments)
            {
                int on = s.Nodes.Count(n => n.On);
                var whole = Check(s.Name + "  —  весь раздел (" + s.Nodes.Count + " приб.)", chosen.Contains(s.Id + "|"));
                whole.FontWeight = FontWeights.SemiBold;
                whole.Tag = new Pick { Segment = s.Id, Zone = "", Title = s.Name };
                checks[s.Id + "|"] = whole;
                Add(whole, s.Id + "|");
                if (!s.Unlocked) picks.Children.Add(new TextBlock { Text = "   «только наблюдение» — управлять из виджета можно будет после разрешения в SCADA", Foreground = Ui.Yellow, FontSize = 11, TextWrapping = TextWrapping.Wrap, Margin = new Thickness(22, 0, 0, 2) });
                foreach (var z in s.Zones)
                {
                    var cnt = s.Nodes.Count(n => n.Zone == z);
                    var zc = Check("зона «" + z + "» (" + cnt + " приб.)", chosen.Contains(s.Id + "|" + z));
                    zc.Margin = new Thickness(24, 2, 0, 2);
                    zc.Tag = new Pick { Segment = s.Id, Zone = z, Title = s.Name + " · " + z };
                    checks[s.Id + "|" + z] = zc;
                    Add(zc, s.Id + "|" + z);
                }
            }
        }

        void Save()
        {
            cfg.Server = server.Text.Trim();
            cfg.Location = (string)(locBox.SelectedItem as ComboBoxItem)?.Tag ?? "";
            cfg.Picks = checks.Where(c => c.Value.IsChecked == true).Select(c =>
            {
                var p = (Pick)c.Value.Tag;
                p.OffOnSleep = sleeps.TryGetValue(c.Key, out var sl) && sl.IsChecked == true;
                return p;
            }).ToList();
            cfg.ShowDevices = showDev.IsChecked == true;
            cfg.Topmost = topmost.IsChecked == true;
            try
            {
                if (!demo) WidgetSettings.Autostart = autostart.IsChecked == true;
                cfg.Save();
            }
            catch (Exception e) { MessageBox.Show(this, e.Message, Title); return; }
            Saved?.Invoke();
            Close();
        }

        // screenshots: tick what the demo shows
        public void DemoPick(params string[] keys)
        {
            foreach (var k in keys) if (checks.TryGetValue(k, out var c)) c.IsChecked = true;
        }
    }
}
