using Avalonia.Controls;
using Avalonia.Interactivity;
using Avalonia.Media;

namespace EchecsInterface.Views;

/// <summary>
/// Fenêtre modale de promotion : retourne la lettre de la pièce (q, r, b ou n), ajoutée à la fin du
/// coup (e7e8q), ou null si le joueur annule.
/// </summary>
public partial class ChoixPromotion : Window
{
    public ChoixPromotion() : this(true) { }

    public ChoixPromotion(bool blancs)
    {
        InitializeComponent();
        var pieces = blancs ? new[] { "♕", "♖", "♗", "♘" } : new[] { "♛", "♜", "♝", "♞" };
        var boutons = new[] { dame, tour, fou, cavalier };
        for (var i = 0; i < 4; i++)
            boutons[i].Content = new TextBlock
            {
                Text = pieces[i],
                FontSize = 40,
                FontFamily = new FontFamily("Segoe UI Symbol, DejaVu Sans, Noto Sans Symbols 2"),
            };
    }

    private void Choisir(object? sender, RoutedEventArgs e) => Close((sender as Button)?.Tag as string);

    private void Annuler(object? sender, RoutedEventArgs e) => Close(null);
}
