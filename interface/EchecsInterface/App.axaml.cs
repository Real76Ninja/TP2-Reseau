using System;
using Avalonia;
using Avalonia.Controls.ApplicationLifetimes;
using Avalonia.Markup.Xaml;
using EchecsInterface.Services;
using EchecsInterface.ViewModels;
using EchecsInterface.Views;

namespace EchecsInterface;

public partial class App : Application
{
    public override void Initialize()
    {
        AvaloniaXamlLoader.Load(this);
    }

    public override void OnFrameworkInitializationCompleted()
    {
        if (ApplicationLifetime is IClassicDesktopStyleApplicationLifetime desktop)
        {
            // Argument : le fichier de configuration du client Go (port de la WebSocket et fichier de jeton).
            ConfigClient? config = null;
            string? erreur = null;
            var args = desktop.Args ?? Array.Empty<string>();
            if (args.Length == 0)
                erreur = "aucun fichier de configuration donné";
            else
                try
                {
                    config = ConfigClient.Charger(args[0]);
                }
                catch (Exception e)
                {
                    erreur = e.Message;
                }

            var vm = new MainViewModel(config, erreur);
            var fenetre = new MainWindow { DataContext = vm };
            if (config is not null)
                fenetre.Title = "Échecs en réseau — " + System.IO.Path.GetFileName(config.Chemin);
            fenetre.Closed += (_, _) => vm.Arreter();
            desktop.MainWindow = fenetre;
        }

        base.OnFrameworkInitializationCompleted();
    }
}
