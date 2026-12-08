using System.Diagnostics;
using System.Linq;
using System.Text.Json;
using Avalonia;
using Avalonia.Headless;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using EchecsInterface.Services;
using EchecsInterface.ViewModels;
using EchecsInterface.Views;

[assembly: AvaloniaTestApplication(typeof(EchecsInterface.Tests.AppDeTest))]

namespace EchecsInterface.Tests;

public static class AppDeTest
{
    public static AppBuilder BuildAvaloniaApp() => AppBuilder.Configure<App>()
        .UseSkia()
        .UseHeadless(new AvaloniaHeadlessPlatformOptions { UseHeadlessDrawing = false });
}

/// <summary>L'interface sans réseau : on lui donne des messages du client Go et on regarde l'état.</summary>
public class InterfaceSansReseau
{
    private static void Recevoir(MainViewModel vm, string json) =>
        vm.Traiter(JsonDocument.Parse(json).RootElement.Clone());

    private static CaseVM Case(MainViewModel vm, string nom) => vm.Cases.Single(c => c.Nom == nom);

    private const string Partie = "6f1c2a9e-0b7d-4c3e-9a51-2d8f4e7b1c03";

    [AvaloniaFact]
    public void PlateauConstruitDepuisLaFen()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"blancs","position":"rnbqkbnr/pppppppp/8/8/4P3/8/PPPP1PPP/RNBQKBNR b KQkq - 0 1"}""");
        Assert.Equal("a8", vm.Cases[0].Nom); // les blancs voient leur camp en bas
        Assert.Equal('P', Case(vm, "e4").Piece);
        Assert.Equal(' ', Case(vm, "e2").Piece);
        Assert.Equal('k', Case(vm, "e8").Piece);
        Assert.Contains("noirs", vm.TexteTour);
    }

    [AvaloniaFact]
    public void LesNoirsVoientLeurCampEnBas()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"noirs","position":"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"}""");
        Assert.Equal("h1", vm.Cases[0].Nom);
        Assert.Equal("a8", vm.Cases[63].Nom);
    }

    [AvaloniaFact]
    public void CoupRefuseRemetLaPiece()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"blancs","position":"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"}""");
        Case(vm, "e2").Cliquer.Execute(null);
        Assert.True(Case(vm, "e2").Selectionnee);
        Recevoir(vm, $$"""{"type":"coups_possibles","partie":"{{Partie}}","coups":["e2e3","e2e4"]}""");
        Assert.True(Case(vm, "e4").Possible);
        Assert.False(Case(vm, "e5").Possible);

        Case(vm, "e4").Cliquer.Execute(null); // affiché tout de suite
        Assert.Equal('P', Case(vm, "e4").Piece);
        Recevoir(vm, """{"type":"resultat","demande":"jouer","succes":false,"code":7,"message":"x"}""");
        Assert.Equal('P', Case(vm, "e2").Piece); // remise à sa case de départ
        Assert.Equal(' ', Case(vm, "e4").Piece);
        Assert.Equal("Ce n'est pas votre tour.", vm.Message);
    }

    [AvaloniaFact]
    public void PromotionDemandeLaPiece()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"blancs","position":"8/4P3/8/8/8/8/k7/4K3 w - - 0 1"}""");
        Case(vm, "e7").Cliquer.Execute(null);
        Recevoir(vm, $$"""{"type":"coups_possibles","partie":"{{Partie}}","coups":["e7e8q","e7e8r","e7e8b","e7e8n"]}""");
        Case(vm, "e8").Cliquer.Execute(null);
        Assert.True(vm.PromotionVisible);
        vm.PromouvoirCommand.Execute("n");
        Assert.False(vm.PromotionVisible);
        Assert.Equal('P', Case(vm, "e8").Piece); // en attente de la réponse du serveur
    }

    [AvaloniaFact]
    public void InvitationEtFinDePartie()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$$"""{"type":"invitation","partie":"{{{Partie}}}","adversaire":{"uuid":"x","utilisateur":"tour-vive-1234"}}""");
        Assert.Single(vm.Invitations);
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"noirs","position":"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"}""");
        Assert.Empty(vm.Invitations);
        Recevoir(vm, $$"""{"type":"nulle_proposee","partie":"{{Partie}}"}""");
        Assert.True(vm.NulleProposee);
        Recevoir(vm, $$"""{"type":"coup","partie":"{{Partie}}","joueur":"adversaire","coup":"d8h4","etat":"mat","position":"rnb1kbnr/pppp1ppp/8/4p3/6Pq/5P2/PPPPP2P/RNBQKBNR w KQkq - 1 3"}""");
        Recevoir(vm, $$"""{"type":"fin","partie":"{{Partie}}","etat":"mat"}""");
        Assert.True(vm.Terminee);
        Assert.False(vm.EnCours);
        Assert.Equal("Échec et mat : les noirs gagnent", vm.TexteTour);
    }
    [AvaloniaFact]
    public void HistoriqueNumeroteDepuisLaFen()
    {
        var vm = new MainViewModel(null, "essai");
        vm.SolitaireCommand.Execute(null);
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"blancs","position":"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"}""");
        Assert.Equal("Stockfish", vm.Adversaire);
        // Comme le pont en solitaire : le coup du joueur arrive avec la position d'après Stockfish.
        Recevoir(vm, $$"""{"type":"coup","partie":"{{Partie}}","joueur":"moi","coup":"e2e4","etat":"en_cours","position":"rnbqkbnr/pp1ppppp/8/2p5/4P3/8/PPPP1PPP/RNBQKBNR w KQkq - 0 2"}""");
        Recevoir(vm, $$"""{"type":"coup","partie":"{{Partie}}","joueur":"stockfish","coup":"c7c5","etat":"en_cours","position":"rnbqkbnr/pp1ppppp/8/2p5/4P3/8/PPPP1PPP/RNBQKBNR w KQkq - 0 2"}""");
        Assert.Equal(new[] { "1. e2e4  (vous)", "1… c7c5  (Stockfish)" }, vm.Historique);
        // « etat » sur la même partie (reconnexion) : l'historique reste.
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"blancs","position":"rnbqkbnr/pp1ppppp/8/2p5/4P3/8/PPPP1PPP/RNBQKBNR w KQkq - 0 2","etat":"en_cours","demi_coups":2}""");
        Assert.Equal(2, vm.Historique.Count);
        Assert.Equal("Contre Stockfish · vous jouez les blancs", vm.TexteAdversaire);
    }

    [AvaloniaFact]
    public void HistoriqueAvecLesNoirsContreStockfish()
    {
        var vm = new MainViewModel(null, "essai");
        vm.SolitaireCommand.Execute(null);
        // Le pont envoie « debut » avec la position d'après le premier coup de Stockfish, puis ce coup.
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"noirs","position":"rnbqkbnr/pppppppp/8/8/4P3/8/PPPP1PPP/RNBQKBNR b KQkq - 0 1"}""");
        Recevoir(vm, $$"""{"type":"coup","partie":"{{Partie}}","joueur":"stockfish","coup":"e2e4","etat":"en_cours","position":"rnbqkbnr/pppppppp/8/8/4P3/8/PPPP1PPP/RNBQKBNR b KQkq - 0 1"}""");
        Recevoir(vm, $$"""{"type":"coup","partie":"{{Partie}}","joueur":"moi","coup":"e7e5","etat":"en_cours","position":"rnbqkbnr/pppp1ppp/8/4p3/4P3/5N2/PPPP1PPP/RNBQKB1R b KQkq - 1 2"}""");
        Recevoir(vm, $$"""{"type":"coup","partie":"{{Partie}}","joueur":"stockfish","coup":"g1f3","etat":"en_cours","position":"rnbqkbnr/pppp1ppp/8/4p3/4P3/5N2/PPPP1PPP/RNBQKB1R b KQkq - 1 2"}""");
        Assert.Equal(new[] { "1. e2e4  (Stockfish)", "1… e7e5  (vous)", "2. g1f3  (Stockfish)" }, vm.Historique);
    }

    [AvaloniaFact]
    public void NomDeLAdversaireDepuisLInvitation()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$$"""{"type":"invitation","partie":"{{{Partie}}}","adversaire":{"uuid":"x","utilisateur":"fou-agile-42"}}""");
        vm.Invitations[0].Accepter.Execute(null);
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"noirs","position":"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"}""");
        Assert.Equal("fou-agile-42", vm.Adversaire);
        Recevoir(vm, $$"""{"type":"coup","partie":"{{Partie}}","joueur":"adversaire","coup":"d2d4","etat":"en_cours","position":"rnbqkbnr/pppppppp/8/8/3P4/8/PPP1PPPP/RNBQKBNR b KQkq - 0 1"}""");
        Assert.Equal("1. d2d4  (fou-agile-42)", vm.Historique[0]);
    }

    [AvaloniaFact]
    public void InterfaceRouverteDejaIdentifiee()
    {
        var vm = new MainViewModel(null, "essai");
        Assert.False(vm.Authentifie);
        Recevoir(vm, """{"type":"serveur","connecte":true}""");
        Assert.True(vm.Authentifie); // le client Go a toujours sa session : pas d'écran de connexion
    }

    [AvaloniaFact]
    public void FenetreDePromotion()
    {
        var vm = new MainViewModel(null, "essai");
        var f = new MainWindow { DataContext = vm };
        f.Show();
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"noirs","position":"4k3/8/8/8/8/8/3p4/K7 b - - 0 1"}""");
        Case(vm, "d2").Cliquer.Execute(null);
        Recevoir(vm, $$"""{"type":"coups_possibles","partie":"{{Partie}}","coups":["d2d1q","d2d1r","d2d1b","d2d1n"]}""");
        Case(vm, "d1").Cliquer.Execute(null);
        Dispatcher.UIThread.RunJobs();

        var fenetre = Assert.IsType<ChoixPromotion>(Assert.Single(f.OwnedWindows));
        var cavalier = Avalonia.Controls.ControlExtensions.FindControl<Avalonia.Controls.Button>(fenetre, "cavalier")!;
        Assert.Equal("♞", ((Avalonia.Controls.TextBlock)cavalier.Content!).Text); // pièces noires
        cavalier.RaiseEvent(new Avalonia.Interactivity.RoutedEventArgs(Avalonia.Controls.Button.ClickEvent));
        Dispatcher.UIThread.RunJobs();

        Assert.Empty(f.OwnedWindows);
        Assert.False(vm.PromotionVisible);
        Assert.Equal('p', Case(vm, "d1").Piece); // coup envoyé (affiché en attendant la réponse)
        f.Close();
    }
}

/// <summary>
/// Essai réel : l'interface, rendue sans écran, parle au vrai client Go (qui parle au serveur).
/// Lancé seulement si ECHECS_CONFIG_CLIENT et ECHECS_MDP sont définis. Les captures vont dans ECHECS_CAPTURES.
/// </summary>
public class InterfaceAvecClient
{
    private static bool Attendre(Func<bool> condition, int secondes = 15)
    {
        var chrono = Stopwatch.StartNew();
        while (chrono.Elapsed.TotalSeconds < secondes)
        {
            Dispatcher.UIThread.RunJobs();
            if (condition()) return true;
            Thread.Sleep(20);
        }
        return false;
    }

    private static void Capturer(MainWindow f, string nom)
    {
        var dossier = Environment.GetEnvironmentVariable("ECHECS_CAPTURES");
        if (string.IsNullOrEmpty(dossier)) return;
        Dispatcher.UIThread.RunJobs();
#pragma warning disable CS0618
        f.CaptureRenderedFrame()?.Save(Path.Combine(dossier, nom + ".png"));
#pragma warning restore CS0618
    }

    [AvaloniaFact]
    public void PartieContreStockfish()
    {
        var chemin = Environment.GetEnvironmentVariable("ECHECS_CONFIG_CLIENT");
        var mdp = Environment.GetEnvironmentVariable("ECHECS_MDP");
        if (string.IsNullOrEmpty(chemin) || string.IsNullOrEmpty(mdp)) return;

        var vm = new MainViewModel(ConfigClient.Charger(chemin), null);
        var f = new MainWindow { DataContext = vm, Width = 1040, Height = 760 };
        f.Show();
        try
        {
            Assert.True(Attendre(() => vm.LienClient), "lien avec le client Go");
            Capturer(f, "1-connexion");

            vm.MotDePasse = mdp;
            if (Environment.GetEnvironmentVariable("ECHECS_INSCRIRE") == "1")
            {
                vm.InscrireCommand.Execute(null);
                Assert.True(Attendre(() => vm.Message.StartsWith("Compte créé")), "inscription : " + vm.Message);
                Capturer(f, "0-inscription");
            }
            vm.ConnecterCommand.Execute(null);
            Assert.True(Attendre(() => vm.Authentifie && vm.ServeurConnecte), "connexion : " + vm.Message);

            vm.SolitaireCommand.Execute(null);
            Assert.True(Attendre(() => vm.Partie is not null), "début : " + vm.Message);
            var noirs = vm.Couleur == "noirs";
            if (noirs) Assert.True(Attendre(() => vm.Position.Split(' ')[1] == "b"), "premier coup de Stockfish");
            Capturer(f, "2-debut");

            var cavalier = vm.Cases.Single(c => c.Nom == (noirs ? "g8" : "g1"));
            cavalier.Cliquer.Execute(null);
            Assert.True(Attendre(() => vm.Cases.Any(c => c.Possible)), "coups possibles");
            Capturer(f, "3-coups-possibles");

            var avant = vm.Position;
            vm.Cases.First(c => c.Possible).Cliquer.Execute(null);
            // Notre coup puis celui de Stockfish : le trait nous revient.
            Assert.True(Attendre(() => vm.Position != avant && vm.Position.Split(' ')[1] == (noirs ? "b" : "w")), "réponse de Stockfish");
            Capturer(f, "4-reponse-stockfish");

            vm.AbandonnerCommand.Execute(null);
            Assert.True(Attendre(() => vm.Terminee), "abandon");
            Capturer(f, "5-fin");
        }
        finally
        {
            vm.Arreter();
            f.Close();
        }
    }
}
