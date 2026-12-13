package api

import (
	"context"
	"crypto/rsa"
	"log/slog"
	"time"

	"github.com/International-Combat-Archery-Alliance/auth"
	"github.com/International-Combat-Archery-Alliance/auth/token"
	"github.com/International-Combat-Archery-Alliance/captcha"
	"github.com/International-Combat-Archery-Alliance/email"
	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/registration"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/International-Combat-Archery-Alliance/middleware"
	"github.com/International-Combat-Archery-Alliance/payments"
	"github.com/google/uuid"
)

var noopLogger = slog.New(slog.DiscardHandler)

var (
	testUserSigner    *token.UserTokenSigner
	testUserValidator *token.KeyCache
)

func init() {
	priv, pub, err := token.GenerateUserDevKeypair()
	if err != nil {
		panic(err)
	}
	testUserSigner, err = token.NewUserTokenSigner(
		map[string]*rsa.PrivateKey{"user-test": priv}, "user-test")
	if err != nil {
		panic(err)
	}
	testUserValidator = token.NewKeyCache("",
		token.WithLocalMode(),
		token.WithDevKeys(map[string]*rsa.PublicKey{"user-test": pub}),
	)
}

// newTestTokenValidator returns a validator sharing the test signer's keys.
func newTestTokenValidator() *token.KeyCache {
	return testUserValidator
}

// generateTestToken generates a valid test access token for a user
func generateTestToken(email string, isAdmin bool) string {
	var roles []auth.Role
	if isAdmin {
		roles = []auth.Role{auth.RoleAdmin}
	}
	tokenStr, _ := testUserSigner.GenerateAccessToken(email, "", roles)
	return tokenStr
}

type mockCaptchaValidator struct {
	ValidateFunc func(ctx context.Context, token string, remoteIP string) (captcha.ValidatedData, error)
}

type mockCaptchaValidatedData struct{}

func (m *mockCaptchaValidatedData) Hostname() string       { return "icaa.world" }
func (m *mockCaptchaValidatedData) Action() string         { return "" }
func (m *mockCaptchaValidatedData) ChallengeTS() time.Time { return time.Now() }

func (m *mockCaptchaValidator) Validate(ctx context.Context, token string, remoteIP string) (captcha.ValidatedData, error) {
	if m.ValidateFunc != nil {
		return m.ValidateFunc(ctx, token, remoteIP)
	}
	return &mockCaptchaValidatedData{}, nil
}

type mockEmailSender struct {
	SendEmailFunc func(ctx context.Context, e email.Email) error
}

func (m *mockEmailSender) SendEmail(ctx context.Context, e email.Email) error {
	if m.SendEmailFunc != nil {
		return m.SendEmailFunc(ctx, e)
	}
	return nil
}

type mockSubscriberManager struct {
	CreateGroupFunc          func(ctx context.Context, name string) (string, error)
	FindOrCreateGroupFunc    func(ctx context.Context, name string) (string, error)
	AddSubscriberToGroupFunc func(ctx context.Context, email, name, groupID string) error
}

func (m *mockSubscriberManager) CreateGroup(ctx context.Context, name string) (string, error) {
	if m.CreateGroupFunc != nil {
		return m.CreateGroupFunc(ctx, name)
	}
	return "mock-group-id", nil
}

func (m *mockSubscriberManager) FindOrCreateGroup(ctx context.Context, name string) (string, error) {
	if m.FindOrCreateGroupFunc != nil {
		return m.FindOrCreateGroupFunc(ctx, name)
	}
	return "mock-group-id", nil
}

func (m *mockSubscriberManager) AddSubscriberToGroup(ctx context.Context, email, name, groupID string) error {
	if m.AddSubscriberToGroupFunc != nil {
		return m.AddSubscriberToGroupFunc(ctx, email, name, groupID)
	}
	return nil
}

type mockCheckoutManager struct {
	CreateCheckoutFunc  func(ctx context.Context, params payments.CheckoutParams) (payments.CheckoutInfo, error)
	ConfirmCheckoutFunc func(ctx context.Context, payload []byte, signature string) (map[string]string, error)
}

func (m *mockCheckoutManager) CreateCheckout(ctx context.Context, params payments.CheckoutParams) (payments.CheckoutInfo, error) {
	if m.CreateCheckoutFunc != nil {
		return m.CreateCheckoutFunc(ctx, params)
	}
	return payments.CheckoutInfo{}, nil
}

func (m *mockCheckoutManager) ConfirmCheckout(ctx context.Context, payload []byte, signature string) (map[string]string, error) {
	if m.ConfirmCheckoutFunc != nil {
		return m.ConfirmCheckoutFunc(ctx, payload, signature)
	}
	return map[string]string{}, nil
}

func ctxWithLogger(ctx context.Context, logger *slog.Logger) context.Context {
	return middleware.CtxWithLogger(ctx, logger)
}

var _ DB = &mockDB{}

type mockDB struct {
	GetEventsFunc                            func(ctx context.Context, limit int32, cursor *string) (events.GetEventsResponse, error)
	CreateEventFunc                          func(ctx context.Context, event events.Event) error
	GetEventFunc                             func(ctx context.Context, id uuid.UUID) (events.Event, error)
	GetEventConsistentFunc                   func(ctx context.Context, id uuid.UUID) (events.Event, error)
	UpdateEventFunc                          func(ctx context.Context, event events.Event) error
	CreateRegistrationFunc                   func(ctx context.Context, registration registration.Registration, event events.Event) error
	GetAllRegistrationsForEventFunc          func(ctx context.Context, eventID uuid.UUID, limit int32, cursor *string) (registration.GetAllRegistrationsResponse, error)
	CreateRegistrationWithPaymentFunc        func(ctx context.Context, reg registration.Registration, intent registration.RegistrationIntent, event events.Event) error
	GetRegistrationFunc                      func(ctx context.Context, eventId uuid.UUID, email string) (registration.Registration, error)
	UpdateRegistrationToPaidFunc             func(ctx context.Context, reg registration.Registration) error
	DeleteExpiredRegistrationFunc            func(ctx context.Context, registration registration.Registration, intent registration.RegistrationIntent, event events.Event) error
	GetRegistrationIntentFunc                func(ctx context.Context, eventId uuid.UUID, email string) (registration.RegistrationIntent, error)
	CreateTeamFunc                           func(ctx context.Context, team teams.Team) error
	GetTeamFunc                              func(ctx context.Context, id uuid.UUID) (teams.Team, error)
	UpdateTeamFunc                           func(ctx context.Context, team teams.Team, previousName string, expectedVersion int) (teams.Team, error)
	SeedParticipationFunc                    func(ctx context.Context, participation teams.Participation, history teams.TeamHistory, expectedEventVersion int) error
	GetParticipationFunc                     func(ctx context.Context, eventID, teamID uuid.UUID) (teams.Participation, error)
	ListParticipationsForEventFunc           func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error)
	ListParticipationsForEventConsistentFunc func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error)
	RemoveParticipationFunc                  func(ctx context.Context, eventID, teamID uuid.UUID, expectedEventVersion int) error
	ListTeamsFunc                            func(ctx context.Context, limit int32, cursor *string) (teams.GetTeamsResponse, error)
	GetGameByNumberFunc                      func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error)
	ListGamesForEventFunc                    func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error)
	ListGamesForEventConsistentFunc          func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error)
	BeginQualifyingWriteFunc                 func(ctx context.Context, eventID uuid.UUID, expectedVersion int, pending games.PendingQualifyingWrite) error
	StageQualifyingGamesFunc                 func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error
	CommitQualifyingWriteFunc                func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite) error
	UpdateGameCheckedFunc                    func(ctx context.Context, eventID uuid.UUID, game games.Game) error
	UpdateGameFormatCheckedFunc              func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error
	UpdateGameResultAdvancingFunc            func(ctx context.Context, eventID uuid.UUID, game games.Game, advances []games.ResultAdvancement, champion games.ChampionChange) error
	CreateScheduledGameFunc                  func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error
	DeleteScheduledGameFunc                  func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error
	UpdateGameScheduleCheckedFunc            func(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated games.Game) error
	OverridePlayoffSidesCheckedFunc          func(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated games.Game) error
	ReplaceBracketFunc                       func(ctx context.Context, eventID uuid.UUID, expectedVersion int, expectedPhase events.EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error
	GetBracketSnapshotFunc                   func(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error)
	FinalizeEventFunc                        func(ctx context.Context, event events.Event, expectedVersion int, expectedPhase events.EventPhase, standings games.FinalStandings) error
	GetFinalStandingsFunc                    func(ctx context.Context, eventID uuid.UUID) (games.FinalStandings, bool, error)
	CreateCircuitFunc                        func(ctx context.Context, circuit circuits.Circuit) error
	GetCircuitFunc                           func(ctx context.Context, id uuid.UUID) (circuits.Circuit, error)
	ListCircuitsFunc                         func(ctx context.Context) ([]circuits.Circuit, error)
	UpdateCircuitFunc                        func(ctx context.Context, circuit circuits.Circuit, expectedVersion int) (circuits.Circuit, error)
	AddMemberEventFunc                       func(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member circuits.MemberEvent) (circuits.Circuit, error)
	UpdateMemberEventFunc                    func(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member circuits.MemberEvent) (circuits.Circuit, error)
	RemoveMemberEventFunc                    func(ctx context.Context, circuitID uuid.UUID, expectedVersion int, eventID uuid.UUID) (circuits.Circuit, error)
	ListMemberCircuitsForEventFunc           func(ctx context.Context, eventID uuid.UUID) ([]circuits.EventMembership, error)
}

func (m *mockDB) DeleteExpiredRegistration(ctx context.Context, registration registration.Registration, intent registration.RegistrationIntent, event events.Event) error {
	return m.DeleteExpiredRegistrationFunc(ctx, registration, intent, event)
}

func (m *mockDB) GetRegistrationIntent(ctx context.Context, eventId uuid.UUID, email string) (registration.RegistrationIntent, error) {
	return m.GetRegistrationIntentFunc(ctx, eventId, email)
}

func (m *mockDB) GetEvents(ctx context.Context, limit int32, cursor *string) (events.GetEventsResponse, error) {
	return m.GetEventsFunc(ctx, limit, cursor)
}

func (m *mockDB) CreateEvent(ctx context.Context, event events.Event) error {
	return m.CreateEventFunc(ctx, event)
}

func (m *mockDB) GetEvent(ctx context.Context, id uuid.UUID) (events.Event, error) {
	if m.GetEventFunc != nil {
		return m.GetEventFunc(ctx, id)
	}
	return events.Event{ID: id, Version: 1, Phase: events.EventPhaseQualifying, TimeZone: time.UTC}, nil
}

func (m *mockDB) GetEventConsistent(ctx context.Context, id uuid.UUID) (events.Event, error) {
	if m.GetEventConsistentFunc != nil {
		return m.GetEventConsistentFunc(ctx, id)
	}
	return m.GetEvent(ctx, id)
}

func (m *mockDB) UpdateEvent(ctx context.Context, event events.Event) error {
	return m.UpdateEventFunc(ctx, event)
}

func (m *mockDB) CreateRegistration(ctx context.Context, reg registration.Registration, event events.Event) error {
	return m.CreateRegistrationFunc(ctx, reg, event)
}

func (m *mockDB) GetAllRegistrationsForEvent(ctx context.Context, eventID uuid.UUID, limit int32, cursor *string) (registration.GetAllRegistrationsResponse, error) {
	return m.GetAllRegistrationsForEventFunc(ctx, eventID, limit, cursor)
}

func (m *mockDB) CreateRegistrationWithPayment(ctx context.Context, reg registration.Registration, intent registration.RegistrationIntent, event events.Event) error {
	if m.CreateRegistrationWithPaymentFunc != nil {
		return m.CreateRegistrationWithPaymentFunc(ctx, reg, intent, event)
	}
	return nil
}

func (m *mockDB) GetRegistration(ctx context.Context, eventId uuid.UUID, email string) (registration.Registration, error) {
	if m.GetRegistrationFunc != nil {
		return m.GetRegistrationFunc(ctx, eventId, email)
	}
	return nil, nil
}

func (m *mockDB) UpdateRegistrationToPaid(ctx context.Context, reg registration.Registration) error {
	if m.UpdateRegistrationToPaidFunc != nil {
		return m.UpdateRegistrationToPaidFunc(ctx, reg)
	}
	return nil
}

func (m *mockDB) CreateTeam(ctx context.Context, team teams.Team) error {
	return m.CreateTeamFunc(ctx, team)
}

func (m *mockDB) GetTeam(ctx context.Context, id uuid.UUID) (teams.Team, error) {
	if m.GetTeamFunc != nil {
		return m.GetTeamFunc(ctx, id)
	}
	return teams.Team{}, teams.NewTeamDoesNotExistError("team not found", nil)
}

func (m *mockDB) UpdateTeam(ctx context.Context, team teams.Team, previousName string, expectedVersion int) (teams.Team, error) {
	return m.UpdateTeamFunc(ctx, team, previousName, expectedVersion)
}

func (m *mockDB) SeedParticipation(ctx context.Context, participation teams.Participation, history teams.TeamHistory, expectedEventVersion int) error {
	return m.SeedParticipationFunc(ctx, participation, history, expectedEventVersion)
}

func (m *mockDB) GetParticipation(ctx context.Context, eventID, teamID uuid.UUID) (teams.Participation, error) {
	return m.GetParticipationFunc(ctx, eventID, teamID)
}

func (m *mockDB) ListParticipationsForEvent(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
	if m.ListParticipationsForEventFunc != nil {
		return m.ListParticipationsForEventFunc(ctx, eventID)
	}
	return nil, nil
}

func (m *mockDB) ListParticipationsForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
	if m.ListParticipationsForEventConsistentFunc != nil {
		return m.ListParticipationsForEventConsistentFunc(ctx, eventID)
	}
	if m.ListParticipationsForEventFunc != nil {
		return m.ListParticipationsForEventFunc(ctx, eventID)
	}
	return nil, nil
}

func (m *mockDB) RemoveParticipation(ctx context.Context, eventID, teamID uuid.UUID, expectedEventVersion int) error {
	if m.RemoveParticipationFunc != nil {
		return m.RemoveParticipationFunc(ctx, eventID, teamID, expectedEventVersion)
	}
	return nil
}

func (m *mockDB) ListTeams(ctx context.Context, limit int32, cursor *string) (teams.GetTeamsResponse, error) {
	return m.ListTeamsFunc(ctx, limit, cursor)
}

func (m *mockDB) GetGameByNumber(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
	return m.GetGameByNumberFunc(ctx, eventID, gameNo)
}

func (m *mockDB) ListGamesForEvent(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
	if m.ListGamesForEventFunc != nil {
		return m.ListGamesForEventFunc(ctx, eventID)
	}
	return nil, nil
}

func (m *mockDB) ListGamesForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
	if m.ListGamesForEventConsistentFunc != nil {
		return m.ListGamesForEventConsistentFunc(ctx, eventID)
	}
	return m.ListGamesForEvent(ctx, eventID)
}

func (m *mockDB) BeginQualifyingWrite(ctx context.Context, eventID uuid.UUID, expectedVersion int, pending games.PendingQualifyingWrite) error {
	if m.BeginQualifyingWriteFunc != nil {
		return m.BeginQualifyingWriteFunc(ctx, eventID, expectedVersion, pending)
	}
	return nil
}

func (m *mockDB) StageQualifyingGames(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error {
	if m.StageQualifyingGamesFunc != nil {
		return m.StageQualifyingGamesFunc(ctx, eventID, pending, gameList)
	}
	return nil
}

func (m *mockDB) CommitQualifyingWrite(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite) error {
	if m.CommitQualifyingWriteFunc != nil {
		return m.CommitQualifyingWriteFunc(ctx, eventID, pending)
	}
	return nil
}

func (m *mockDB) UpdateGameChecked(ctx context.Context, eventID uuid.UUID, game games.Game) error {
	return m.UpdateGameCheckedFunc(ctx, eventID, game)
}

func (m *mockDB) UpdateGameFormatChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
	if m.UpdateGameFormatCheckedFunc != nil {
		return m.UpdateGameFormatCheckedFunc(ctx, eventID, expectedVersion, game)
	}
	return nil
}

func (m *mockDB) UpdateGameResultAdvancing(ctx context.Context, eventID uuid.UUID, game games.Game, advances []games.ResultAdvancement, champion games.ChampionChange) error {
	if m.UpdateGameResultAdvancingFunc != nil {
		return m.UpdateGameResultAdvancingFunc(ctx, eventID, game, advances, champion)
	}
	return nil
}

func (m *mockDB) CreateScheduledGame(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
	if m.CreateScheduledGameFunc != nil {
		return m.CreateScheduledGameFunc(ctx, eventID, expectedVersion, game)
	}
	return nil
}

func (m *mockDB) DeleteScheduledGame(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
	if m.DeleteScheduledGameFunc != nil {
		return m.DeleteScheduledGameFunc(ctx, eventID, expectedVersion, game)
	}
	return nil
}

func (m *mockDB) UpdateGameScheduleChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated games.Game) error {
	if m.UpdateGameScheduleCheckedFunc != nil {
		return m.UpdateGameScheduleCheckedFunc(ctx, eventID, expectedVersion, stored, updated)
	}
	return nil
}

func (m *mockDB) OverridePlayoffSidesChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated games.Game) error {
	if m.OverridePlayoffSidesCheckedFunc != nil {
		return m.OverridePlayoffSidesCheckedFunc(ctx, eventID, expectedVersion, stored, updated)
	}
	return nil
}

func (m *mockDB) ReplaceBracket(ctx context.Context, eventID uuid.UUID, expectedVersion int, expectedPhase events.EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error {
	if m.ReplaceBracketFunc != nil {
		return m.ReplaceBracketFunc(ctx, eventID, expectedVersion, expectedPhase, snapshot, lastGameNo, bracket)
	}
	return nil
}

func (m *mockDB) GetBracketSnapshot(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error) {
	if m.GetBracketSnapshotFunc != nil {
		return m.GetBracketSnapshotFunc(ctx, eventID)
	}
	return games.BracketSnapshot{}, false, nil
}

func (m *mockDB) FinalizeEvent(ctx context.Context, event events.Event, expectedVersion int, expectedPhase events.EventPhase, standings games.FinalStandings) error {
	if m.FinalizeEventFunc != nil {
		return m.FinalizeEventFunc(ctx, event, expectedVersion, expectedPhase, standings)
	}
	return nil
}

func (m *mockDB) GetFinalStandings(ctx context.Context, eventID uuid.UUID) (games.FinalStandings, bool, error) {
	if m.GetFinalStandingsFunc != nil {
		return m.GetFinalStandingsFunc(ctx, eventID)
	}
	return games.FinalStandings{}, false, nil
}

func (m *mockDB) CreateCircuit(ctx context.Context, circuit circuits.Circuit) error {
	if m.CreateCircuitFunc != nil {
		return m.CreateCircuitFunc(ctx, circuit)
	}
	return nil
}

func (m *mockDB) GetCircuit(ctx context.Context, id uuid.UUID) (circuits.Circuit, error) {
	if m.GetCircuitFunc != nil {
		return m.GetCircuitFunc(ctx, id)
	}
	return circuits.Circuit{}, circuits.NewCircuitDoesNotExistError("circuit not found", nil)
}

func (m *mockDB) ListCircuits(ctx context.Context) ([]circuits.Circuit, error) {
	if m.ListCircuitsFunc != nil {
		return m.ListCircuitsFunc(ctx)
	}
	return nil, nil
}

func (m *mockDB) UpdateCircuit(ctx context.Context, circuit circuits.Circuit, expectedVersion int) (circuits.Circuit, error) {
	if m.UpdateCircuitFunc != nil {
		return m.UpdateCircuitFunc(ctx, circuit, expectedVersion)
	}
	return circuits.Circuit{}, nil
}

func (m *mockDB) AddMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member circuits.MemberEvent) (circuits.Circuit, error) {
	if m.AddMemberEventFunc != nil {
		return m.AddMemberEventFunc(ctx, circuitID, expectedVersion, member)
	}
	return circuits.Circuit{}, nil
}

func (m *mockDB) UpdateMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member circuits.MemberEvent) (circuits.Circuit, error) {
	if m.UpdateMemberEventFunc != nil {
		return m.UpdateMemberEventFunc(ctx, circuitID, expectedVersion, member)
	}
	return circuits.Circuit{}, nil
}

func (m *mockDB) RemoveMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, eventID uuid.UUID) (circuits.Circuit, error) {
	if m.RemoveMemberEventFunc != nil {
		return m.RemoveMemberEventFunc(ctx, circuitID, expectedVersion, eventID)
	}
	return circuits.Circuit{}, nil
}

func (m *mockDB) ListMemberCircuitsForEvent(ctx context.Context, eventID uuid.UUID) ([]circuits.EventMembership, error) {
	if m.ListMemberCircuitsForEventFunc != nil {
		return m.ListMemberCircuitsForEventFunc(ctx, eventID)
	}
	return nil, nil
}
