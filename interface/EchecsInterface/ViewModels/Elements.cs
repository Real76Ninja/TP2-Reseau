using System;
using Avalonia.Media;
using CommunityToolkit.Mvvm.ComponentModel;
using CommunityToolkit.Mvvm.Input;

namespace EchecsInterface.ViewModels;

/// <summary>Une case de l'échiquier, dans l'ordre d'affichage (de haut en bas, de gauche à droite).</summary>
public partial class CaseVM : ObservableObject
{
    private static readonly IBrush Claire = Brush.Parse("#F0D9B5");
    private static readonly IBrush Foncee = Brush.Parse("#B58863");
    private static readonly IBrush SelClaire = Brush.Parse("#F7EC74");
    private static readonly IBrush SelFoncee = Brush.Parse("#DAC34B");
    private static readonly IBrush PossClaire = Brush.Parse("#A9D18E");
    private static readonly IBrush PossFoncee = Brush.Parse("#7FA650");
    private static readonly IBrush DerClaire = Brush.Parse("#E6E0A0");
    private static readonly IBrush DerFoncee = Brush.Parse("#BFAE5E");

    public CaseVM(string nom, bool claire, Action<CaseVM> cliquer)
    {
        Nom = nom;
        EstClaire = claire;
        Cliquer = new RelayCommand(() => cliquer(this));
    }

    public string Nom { get; }
    public bool EstClaire { get; }
    public IRelayCommand Cliquer { get; }

    /// <summary>La lettre FEN de la pièce (' ' si la case est vide).</summary>
    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(Symbole))]
    public partial char Piece { get; set; } = ' ';

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(Fond))]
    public partial bool Selectionnee { get; set; }

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(Fond))]
    [NotifyPropertyChangedFor(nameof(Marque))]
    public partial bool Possible { get; set; }

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(Fond))]
    public partial bool Dernier { get; set; }

    /// <summary>Numéro de rangée (cases de la colonne de gauche) et lettre de colonne (rangée du bas).</summary>
    public string EtiquetteRangee { get; set; } = "";
    public string EtiquetteColonne { get; set; } = "";

    public string Symbole => Piece switch
    {
        'K' => "♔", 'Q' => "♕", 'R' => "♖", 'B' => "♗", 'N' => "♘", 'P' => "♙",
        'k' => "♚", 'q' => "♛", 'r' => "♜", 'b' => "♝", 'n' => "♞", 'p' => "♟",
        _ => "",
    };

    /// <summary>Un point sur une case vide où la pièce choisie peut aller.</summary>
    public string Marque => Possible && Piece == ' ' ? "●" : "";

    public IBrush Fond =>
        Selectionnee ? (EstClaire ? SelClaire : SelFoncee)
        : Possible ? (EstClaire ? PossClaire : PossFoncee)
        : Dernier ? (EstClaire ? DerClaire : DerFoncee)
        : (EstClaire ? Claire : Foncee);
}

public sealed class JoueurVM
{
    public required string Uuid { get; init; }
    public required string Utilisateur { get; init; }
    public required IRelayCommand Inviter { get; init; }
}

public sealed class InvitationVM
{
    public required string Partie { get; init; }
    public required string Adversaire { get; init; }
    public required IRelayCommand Accepter { get; init; }
    public required IRelayCommand Refuser { get; init; }
}

public sealed class PartieSauvVM
{
    public required string Uuid { get; init; }
    public required string Titre { get; init; }
    public required string Details { get; init; }
    public required bool PeutReprendre { get; init; }
    public required IRelayCommand Reprendre { get; init; }
}
