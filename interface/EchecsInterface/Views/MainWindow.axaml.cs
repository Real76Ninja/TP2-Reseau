using System.Collections.Specialized;
using System.ComponentModel;
using Avalonia.Controls;
using EchecsInterface.ViewModels;

namespace EchecsInterface.Views;

public partial class MainWindow : Window
{
    private MainViewModel? _vm;

    public MainWindow()
    {
        InitializeComponent();
        DataContextChanged += (_, _) =>
        {
            if (_vm is not null)
            {
                _vm.PropertyChanged -= Changement;
                _vm.Historique.CollectionChanged -= NouveauCoup;
            }
            _vm = DataContext as MainViewModel;
            if (_vm is not null)
            {
                _vm.PropertyChanged += Changement;
                _vm.Historique.CollectionChanged += NouveauCoup;
            }
        };
    }

    private async void Changement(object? sender, PropertyChangedEventArgs e)
    {
        if (_vm is null) return;
        if (e.PropertyName == nameof(MainViewModel.PromotionVisible) && _vm.PromotionVisible)
        {
            // Le modèle de vue demande la pièce ; la vue ouvre la fenêtre et lui rend le choix.
            var choix = await new ChoixPromotion(_vm.Couleur == "blancs").ShowDialog<string?>(this);
            _vm.PromouvoirCommand.Execute(choix ?? "annuler");
        }
    }

    private void NouveauCoup(object? sender, NotifyCollectionChangedEventArgs e)
    {
        if (historique.ItemCount > 0)
            historique.ScrollIntoView(historique.ItemCount - 1); // dernier coup visible
    }
}
