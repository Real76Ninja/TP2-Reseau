using System;
using System.Collections.Generic;
using System.Collections.ObjectModel;
using System.Linq;
using System.Text.Json;
using System.Threading;
using Avalonia.Threading;
using CommunityToolkit.Mvvm.ComponentModel;
using CommunityToolkit.Mvvm.Input;
using EchecsInterface.Services;

namespace EchecsInterface.ViewModels;

/// <summary>
/// Interface mince : n'affiche que ce que le client Go envoie et lui transmet les clics.
/// Aucune règle du jeu ici : les coups possibles, la validité des coups et la fin de partie
/// viennent tous du serveur.
/// </summary>
public partial class MainViewModel : ViewModelBase
{
    private readonly ConfigClient? _config;
    private readonly Pont? _pont;
    private readonly CancellationTokenSource _arret = new();
    private readonly DispatcherTimer _rafraichir;

    private CaseVM? _selection;
    private List<string> _coupsSelection = new();
    private string? _coupEnAttente; // coup de promotion en attente du choix de la pièce
    private bool? _statutDemande;
    private readonly Dictionary<string, string> _noms = new(); // partie -> nom de l'adversaire
    private string? _inviteEnAttente;   // nom du joueur qu'on vient d'inviter
    private bool _soloEnAttente;        // on vient de demander une partie contre Stockfish
    private int _demiCoups;             // demi-coups joués dans la partie affichée

    public MainViewModel() : this(null, "aucun fichier de configuration") { }

    public MainViewModel(ConfigClient? config, string? erreur)
    {
        _config = config;
        for (var i = 0; i < 64; i++)
            Cases.Add(new CaseVM("", false, _ => { }));
        Orienter();
        AfficherPosition(PositionDepart);

        Invitations.CollectionChanged += (_, _) => OnPropertyChanged(nameof(AInvitations));
        Joueurs.CollectionChanged += (_, _) => OnPropertyChanged(nameof(SansJoueurs));
        Parties.CollectionChanged += (_, _) => OnPropertyChanged(nameof(SansParties));

        _rafraichir = new DispatcherTimer { Interval = TimeSpan.FromSeconds(10) };
        _rafraichir.Tick += (_, _) => RafraichirListes();

        if (config is null)
        {
            Message = "Configuration illisible : " + erreur + ". Usage : EchecsInterface <config-client.json>";
            return;
        }
        Utilisateur = config.Utilisateur() ?? "";
        _pont = new Pont(config);
        _pont.Recu += Traiter;
        _pont.Lien += lien =>
        {
            LienClient = lien;
            if (!lien)
                ServeurConnecte = false;
        };
        _ = _pont.Boucle(_arret.Token);
    }

    public void Arreter() => _arret.Cancel();

    // ------------------------------------------------------------------
    // État affiché
    // ------------------------------------------------------------------

    private const string PositionDepart = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1";

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(TexteConnexion))]
    public partial bool LienClient { get; set; }

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(TexteConnexion))]
    public partial bool ServeurConnecte { get; set; }

    public string TexteConnexion =>
        !LienClient ? "Client Go injoignable" : ServeurConnecte ? "Connecté au serveur" : "Non connecté au serveur";

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(TexteCompte))]
    public partial string Utilisateur { get; set; } = "";

    public string TexteCompte => Utilisateur == ""
        ? "Aucun compte enregistré dans la configuration : inscrivez-vous."
        : "Nom d'utilisateur : " + Utilisateur;

    [ObservableProperty]
    public partial string MotDePasse { get; set; } = "";

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(PasAuthentifie))]
    public partial bool Authentifie { get; set; }

    public bool PasAuthentifie => !Authentifie;

    [ObservableProperty]
    public partial string Message { get; set; } = "";

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(TexteStatut))]
    public partial bool Actif { get; set; } = true;

    public string TexteStatut => Actif ? "Passer inactif (sauvegarde la partie)" : "Passer actif";

    public ObservableCollection<CaseVM> Cases { get; } = new();
    public ObservableCollection<string> Historique { get; } = new();
    public ObservableCollection<JoueurVM> Joueurs { get; } = new();
    public ObservableCollection<InvitationVM> Invitations { get; } = new();
    public ObservableCollection<PartieSauvVM> Parties { get; } = new();

    public string[] Niveaux { get; } = { "debutant", "faible", "moyen", "expert" };

    [ObservableProperty]
    public partial string NiveauChoisi { get; set; } = "debutant";

    // Partie affichée
    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(AUnePartie))]
    [NotifyPropertyChangedFor(nameof(SansPartie))]
    [NotifyPropertyChangedFor(nameof(OpacitePlateau))]
    [NotifyPropertyChangedFor(nameof(EnCours))]
    [NotifyPropertyChangedFor(nameof(TexteTour))]
    public partial string? Partie { get; set; }

    public bool AUnePartie => Partie is not null;
    public double OpacitePlateau => Partie is null ? 0.45 : 1.0;
    public bool AInvitations => Invitations.Count > 0;
    public bool SansJoueurs => Joueurs.Count == 0;
    public bool SansParties => Parties.Count == 0;
    public bool SansPartie => Partie is null;

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(TexteTour))]
    [NotifyPropertyChangedFor(nameof(TexteAdversaire))]
    public partial string Couleur { get; set; } = "blancs";

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(TexteTour))]
    public partial string Position { get; set; } = PositionDepart;

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(TexteTour))]
    [NotifyPropertyChangedFor(nameof(EnCours))]
    public partial string EtatPartie { get; set; } = "en_cours";

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(EnCours))]
    [NotifyPropertyChangedFor(nameof(TexteTour))]
    public partial bool Terminee { get; set; }

    [ObservableProperty]
    public partial bool NulleProposee { get; set; }

    [ObservableProperty]
    public partial bool PromotionVisible { get; set; }

    [ObservableProperty]
    [NotifyPropertyChangedFor(nameof(TexteAdversaire))]
    public partial string Adversaire { get; set; } = "";

    public string TexteAdversaire =>
        Partie is null ? "" : (Adversaire == "" ? "" : $"Contre {Adversaire} · ") + $"vous jouez les {Couleur}";

    public bool EnCours => AUnePartie && !Terminee;

    private bool TraitAuxBlancs => Position.Split(' ').ElementAtOrDefault(1) != "b";
    private bool MonTour => TraitAuxBlancs == (Couleur == "blancs");

    public string TexteTour
    {
        get
        {
            if (Partie is null) return "";
            var trait = TraitAuxBlancs ? "blancs" : "noirs";
            return EtatPartie switch
            {
                "mat" => $"Échec et mat : les {(TraitAuxBlancs ? "noirs" : "blancs")} gagnent",
                "pat" => "Pat : partie nulle",
                "nulle" => "Partie nulle",
                "abandon" => "Partie terminée par abandon",
                "suspendue" => "Partie suspendue",
                "echec" => $"Échec ! Trait aux {trait}" + (MonTour ? " (à vous)" : ""),
                _ => $"Trait aux {trait}" + (MonTour ? " (à vous)" : ""),
            };
        }
    }

    // ------------------------------------------------------------------
    // Actions du joueur
    // ------------------------------------------------------------------

    private void Envoyer(object demande)
    {
        if (_pont is null) return;
        _ = EnvoyerAsync(demande);
    }

    private async System.Threading.Tasks.Task EnvoyerAsync(object demande)
    {
        if (!await _pont!.Envoyer(demande))
            Message = "Le client Go n'est pas joint.";
    }

    [RelayCommand]
    private void Inscrire()
    {
        Envoyer(new { type = "inscription", mot_de_passe = MotDePasse });
        Message = "Inscription…";
    }

    [RelayCommand]
    private void Connecter()
    {
        Envoyer(new { type = "connexion", mot_de_passe = MotDePasse });
        Message = "Connexion…";
    }

    [RelayCommand]
    private void RafraichirListes()
    {
        if (!Authentifie) return;
        Envoyer(new { type = "joueurs" });
        Envoyer(new { type = "parties" });
    }

    [RelayCommand]
    private void Solitaire()
    {
        _soloEnAttente = true;
        Envoyer(new { type = "solitaire", niveau = NiveauChoisi });
    }

    [RelayCommand]
    private void BasculerStatut()
    {
        _statutDemande = !Actif;
        Envoyer(new { type = "statut", actif = !Actif });
    }

    [RelayCommand]
    private void ProposerNulle()
    {
        if (Partie is null) return;
        Envoyer(new { type = "nulle", partie = Partie, choix = "proposer" });
    }

    [RelayCommand]
    private void RepondreNulle(string choix)
    {
        if (Partie is null) return;
        NulleProposee = false;
        Envoyer(new { type = "nulle", partie = Partie, choix });
    }

    [RelayCommand]
    private void Abandonner()
    {
        if (Partie is null) return;
        Envoyer(new { type = "abandonner", partie = Partie });
    }

    [RelayCommand]
    private void Sauvegarder()
    {
        if (Partie is null) return;
        Envoyer(new { type = "sauvegarder", partie = Partie });
    }

    [RelayCommand]
    private void FermerPartie()
    {
        Partie = null;
        Terminee = false;
        EffacerSelection();
        AfficherPosition(PositionDepart);
    }

    [RelayCommand]
    private void Promouvoir(string piece)
    {
        PromotionVisible = false;
        if (_coupEnAttente is null) return;
        if (piece != "annuler")
            Jouer(_coupEnAttente + piece);
        _coupEnAttente = null;
    }

    private void CliquerCase(CaseVM c)
    {
        if (!EnCours || PromotionVisible) return;

        if (_selection is not null && _selection != c)
        {
            var coup = _selection.Nom + c.Nom;
            // Promotion : le serveur a annoncé des coups de cinq caractères (e7e8q, e7e8r…).
            if (_coupsSelection.Any(x => x.Length == 5 && x.StartsWith(coup, StringComparison.Ordinal)))
            {
                _coupEnAttente = coup;
                PromotionVisible = true;
                return;
            }
            if (c.Possible || !EstAMoi(c.Piece))
            {
                Jouer(coup);
                return;
            }
        }

        var dejaChoisie = _selection == c;
        EffacerSelection();
        if (EstAMoi(c.Piece) && !dejaChoisie)
        {
            _selection = c;
            c.Selectionnee = true;
            Envoyer(new { type = "coups_possibles", partie = Partie, @case = c.Nom });
        }
    }

    private bool EstAMoi(char piece) =>
        piece != ' ' && char.IsUpper(piece) == (Couleur == "blancs");

    private void Jouer(string coup)
    {
        // Le coup est montré tout de suite ; s'il est refusé, la position reçue du serveur est réaffichée.
        var depart = Cases.First(x => x.Nom == coup[..2]);
        var arrivee = Cases.First(x => x.Nom == coup[2..4]);
        arrivee.Piece = depart.Piece;
        depart.Piece = ' ';
        EffacerSelection();
        Envoyer(new { type = "jouer", partie = Partie, coup });
    }

    private void EffacerSelection()
    {
        if (_selection is not null) _selection.Selectionnee = false;
        _selection = null;
        _coupsSelection = new();
        foreach (var c in Cases) c.Possible = false;
    }

    // ------------------------------------------------------------------
    // Messages du client Go
    // ------------------------------------------------------------------

    private static string Txt(JsonElement e, string nom) =>
        e.TryGetProperty(nom, out var v) && v.ValueKind == JsonValueKind.String ? v.GetString() ?? "" : "";

    private static bool Vrai(JsonElement e, string nom) =>
        e.TryGetProperty(nom, out var v) && v.ValueKind == JsonValueKind.True;

    private static int Num(JsonElement e, string nom) =>
        e.TryGetProperty(nom, out var v) && v.TryGetInt32(out var n) ? n : -1;

    private static string TexteCode(int code) => code switch
    {
        3 => "Joueur inconnu.",
        4 => "Adversaire indisponible.",
        5 => "Coup invalide.",
        6 => "Partie inexistante, terminée ou suspendue.",
        7 => "Ce n'est pas votre tour.",
        8 => "Vous avez déjà une partie en cours.",
        9 => "Identification refusée : reconnectez-vous.",
        10 => "Mot de passe invalide.",
        11 => "Trop d'essais : patientez avant de réessayer.",
        12 => "Donnée invalide (mot de passe : au moins 10 caractères).",
        13 => "Serveur injoignable ou session perdue.",
        _ => "Erreur.",
    };

    internal void Traiter(JsonElement m)
    {
        var partie = Txt(m, "partie");
        switch (Txt(m, "type"))
        {
            case "serveur":
                ServeurConnecte = Vrai(m, "connecte");
                if (ServeurConnecte && !Authentifie)
                {
                    // Interface rouverte alors que le client Go a toujours sa session.
                    Authentifie = true;
                    Utilisateur = _config?.Utilisateur() ?? Utilisateur;
                    _rafraichir.Start();
                    RafraichirListes();
                }
                break;

            case "resultat":
                TraiterResultat(m);
                break;

            case "joueurs":
                Joueurs.Clear();
                if (m.TryGetProperty("joueurs", out var js) && js.ValueKind == JsonValueKind.Array)
                    foreach (var j in js.EnumerateArray())
                    {
                        var uuid = Txt(j, "uuid");
                        var nom = Txt(j, "utilisateur");
                        Joueurs.Add(new JoueurVM
                        {
                            Uuid = uuid,
                            Utilisateur = nom,
                            Inviter = new RelayCommand(() =>
                            {
                                _inviteEnAttente = nom;
                                Envoyer(new { type = "inviter", adversaire = uuid });
                            }),
                        });
                    }
                break;

            case "parties":
                Parties.Clear();
                if (m.TryGetProperty("parties", out var ps) && ps.ValueKind == JsonValueKind.Array)
                    foreach (var p in ps.EnumerateArray())
                    {
                        var uuid = Txt(p, "uuid");
                        var enLigne = Txt(p, "mode") == "en_ligne";
                        _noms[uuid] = enLigne ? Txt(p, "adversaire") : "Stockfish";
                        Parties.Add(new PartieSauvVM
                        {
                            Uuid = uuid,
                            Titre = (enLigne ? "Contre " + Txt(p, "adversaire") : "Contre Stockfish")
                                    + " (" + Txt(p, "couleur") + ")",
                            Details = enLigne
                                ? (Vrai(p, "adversaire_connecte") ? "adversaire connecté" : "adversaire absent")
                                : "solitaire",
                            PeutReprendre = !enLigne || Vrai(p, "adversaire_connecte"),
                            Reprendre = new RelayCommand(() => Envoyer(new { type = "reprendre", partie = uuid })),
                        });
                    }
                break;

            case "invitation":
            {
                var adv = m.TryGetProperty("adversaire", out var a) ? Txt(a, "utilisateur") : "?";
                if (Invitations.Any(i => i.Partie == partie)) break;
                _noms[partie] = adv;
                InvitationVM? inv = null;
                inv = new InvitationVM
                {
                    Partie = partie,
                    Adversaire = adv,
                    Accepter = new RelayCommand(() =>
                    {
                        Invitations.Remove(inv!);
                        Envoyer(new { type = "repondre", partie, accepte = true });
                    }),
                    Refuser = new RelayCommand(() =>
                    {
                        Invitations.Remove(inv!);
                        Envoyer(new { type = "repondre", partie, accepte = false });
                    }),
                };
                Invitations.Add(inv);
                Message = adv + " vous invite à une partie.";
                break;
            }

            case "invitation_refusee":
                Message = "Invitation refusée ou expirée.";
                break;

            case "debut":
                Debut(m, partie);
                break;

            case "coup":
                if (partie != Partie) break;
                Position = Txt(m, "position");
                EtatPartie = Txt(m, "etat");
                MarquerDernier(Txt(m, "coup"));
                AjouterHistorique(Txt(m, "coup"), Txt(m, "joueur"));
                EffacerSelection();
                AfficherPosition(Position);
                break;

            case "coups_possibles":
                if (partie != Partie || _selection is null) break;
                _coupsSelection = m.TryGetProperty("coups", out var cs) && cs.ValueKind == JsonValueKind.Array
                    ? cs.EnumerateArray().Select(x => x.GetString() ?? "").ToList()
                    : new();
                foreach (var coup in _coupsSelection.Where(x => x.Length >= 4 && x.StartsWith(_selection.Nom)))
                {
                    var cible = Cases.FirstOrDefault(x => x.Nom == coup[2..4]);
                    if (cible is not null) cible.Possible = true;
                }
                break;

            case "nulle_proposee":
                if (partie == Partie)
                {
                    NulleProposee = true;
                    Message = "Votre adversaire propose la nulle.";
                }
                break;

            case "nulle_refusee":
                if (partie == Partie) Message = "Proposition de nulle refusée.";
                break;

            case "fin":
                if (partie != Partie) break;
                EtatPartie = Txt(m, "etat");
                Terminee = true;
                NulleProposee = false;
                EffacerSelection();
                Message = TexteTour;
                RafraichirListes();
                break;

            case "suspendue":
                if (partie == Partie)
                {
                    EtatPartie = "suspendue";
                    Terminee = true;
                    NulleProposee = false;
                    EffacerSelection();
                    Message = "Partie sauvegardée : reprenez-la depuis la liste des parties.";
                }
                RafraichirListes();
                break;
        }
    }

    private void TraiterResultat(JsonElement m)
    {
        var demande = Txt(m, "demande");
        var code = Num(m, "code");
        if (!Vrai(m, "succes"))
        {
            if (demande == "jouer")
            {
                EffacerSelection();
                AfficherPosition(Position); // remet la pièce à sa case de départ
            }
            if (demande == "statut") _statutDemande = null;
            if (code == 9 && demande != "connexion")
            {
                Authentifie = false;
                _rafraichir.Stop();
            }
            Message = TexteCode(code);
            return;
        }

        switch (demande)
        {
            case "inscription":
                Utilisateur = Txt(m, "utilisateur");
                Message = $"Compte créé : votre nom d'utilisateur est « {Utilisateur} ». Vous pouvez vous connecter.";
                break;
            case "connexion":
                Utilisateur = Txt(m, "utilisateur");
                MotDePasse = "";
                Authentifie = true;
                Actif = true;
                Message = "Connecté.";
                _rafraichir.Start();
                RafraichirListes();
                break;
            case "inviter":
                if (_inviteEnAttente is not null && Txt(m, "partie") != "")
                    _noms[Txt(m, "partie")] = _inviteEnAttente;
                Message = "Invitation envoyée" + (_inviteEnAttente is null ? "." : $" à {_inviteEnAttente}.");
                _inviteEnAttente = null;
                break;
            case "statut":
                if (_statutDemande is { } s) Actif = s;
                _statutDemande = null;
                Message = Actif ? "Statut : actif." : "Statut : inactif.";
                RafraichirListes();
                break;
            case "nulle":
                Message = "Demande transmise.";
                break;
        }
    }

    private void Debut(JsonElement m, string partie)
    {
        if (partie != Partie) Historique.Clear(); // « etat » sur la même partie : on garde l'historique
        if (_soloEnAttente && !_noms.ContainsKey(partie)) _noms[partie] = "Stockfish";
        _soloEnAttente = false;
        Adversaire = _noms.TryGetValue(partie, out var nom) ? nom : "";
        Partie = partie;
        Couleur = Txt(m, "couleur") == "noirs" ? "noirs" : "blancs";
        Position = Txt(m, "position");
        _demiCoups = DemiCoupsDe(Position);
        var etat = Txt(m, "etat");
        EtatPartie = etat == "" ? "en_cours" : etat;
        Terminee = false;
        NulleProposee = false;
        PromotionVisible = false;
        _coupEnAttente = null;
        var inv = Invitations.FirstOrDefault(i => i.Partie == partie);
        if (inv is not null) Invitations.Remove(inv);
        EffacerSelection();
        Orienter();
        MarquerDernier(Txt(m, "dernier_coup"));
        AfficherPosition(Position);
        Message = $"Partie commencée : vous jouez les {Couleur}.";
        OnPropertyChanged(nameof(TexteAdversaire));
    }

    // ------------------------------------------------------------------
    // Échiquier
    // ------------------------------------------------------------------

    /// <summary>Recrée les 64 cases dans l'ordre d'affichage : les noirs voient leur camp en bas.</summary>
    private void Orienter()
    {
        var noirs = Couleur == "noirs";
        for (var i = 0; i < 64; i++)
        {
            int ligne = i / 8, colonne = i % 8;
            var rangee = noirs ? ligne + 1 : 8 - ligne;
            var fichier = noirs ? 7 - colonne : colonne;
            var nom = $"{(char)('a' + fichier)}{rangee}";
            var c = new CaseVM(nom, (fichier + rangee) % 2 == 1, CliquerCase)
            {
                EtiquetteRangee = colonne == 0 ? rangee.ToString() : "",
                EtiquetteColonne = ligne == 7 ? ((char)('a' + fichier)).ToString() : "",
            };
            Cases[i] = c;
        }
    }

    private void AfficherPosition(string fen)
    {
        var lignes = fen.Split(' ')[0].Split('/');
        var pieces = new Dictionary<string, char>();
        for (var r = 0; r < 8 && r < lignes.Length; r++)
        {
            var f = 0;
            foreach (var ch in lignes[r])
            {
                if (char.IsDigit(ch)) f += ch - '0';
                else if (f < 8) pieces[$"{(char)('a' + f++)}{8 - r}"] = ch;
            }
        }
        foreach (var c in Cases)
            c.Piece = pieces.TryGetValue(c.Nom, out var p) ? p : ' ';
    }

    /// <summary>
    /// Ajoute un demi-coup à l'historique. Le compteur part de la FEN du « debut » (numéro du coup et
    /// trait) : il reste juste après une reprise. On ne le relit pas dans la FEN de chaque « coup » :
    /// en solitaire, le coup du joueur arrive avec la position d'après la réponse de Stockfish.
    /// </summary>
    private void AjouterHistorique(string coup, string joueur)
    {
        if (coup == "") return;
        // La couleur de celui qui joue fixe la parité : un coup des blancs est un demi-coup pair.
        // Si elle ne correspond pas, la position du « debut » contenait déjà ce coup (premier coup
        // de Stockfish quand on a les noirs) : on recale le compteur.
        var parBlancs = joueur == "moi" ? Couleur == "blancs" : Couleur != "blancs";
        if ((_demiCoups % 2 == 0) != parBlancs)
            _demiCoups += _demiCoups > 0 ? -1 : 1;
        var numero = _demiCoups / 2 + 1;
        var qui = joueur switch { "moi" => "vous", "stockfish" => "Stockfish", _ => Adversaire == "" ? "adversaire" : Adversaire };
        Historique.Add(_demiCoups % 2 == 0 ? $"{numero}. {coup}  ({qui})" : $"{numero}… {coup}  ({qui})");
        _demiCoups++;
    }

    /// <summary>Demi-coups joués d'après une FEN : (numéro du coup − 1) × 2, plus 1 si les noirs ont le trait.</summary>
    private static int DemiCoupsDe(string fen)
    {
        var champs = fen.Split(' ');
        var numero = champs.Length >= 6 && int.TryParse(champs[5], out var n) ? n : 1;
        return (numero - 1) * 2 + (champs.ElementAtOrDefault(1) == "b" ? 1 : 0);
    }

    private void MarquerDernier(string coup)
    {
        foreach (var c in Cases)
            c.Dernier = coup.Length >= 4 && (c.Nom == coup[..2] || c.Nom == coup[2..4]);
    }
}
