package diagnostics

import (
	"fmt"
	"strings"
	"time"
)

// RenderResult uses only reviewed native categories and constant text. It
// emits no raw exception, upstream message, resource label or private fact.
func RenderResult(result Result, locale string) string {
	r := OwnerProjection(result)
	ru := strings.HasPrefix(locale, "ru")
	message := "The result of the operation could not be verified."
	if ru {
		message = "Результат операции не удалось подтвердить."
	}
	switch r.Outcome {
	case OutcomeSucceeded:
		if ru {
			message = "Заявленный результат этой операции подтверждён."
		} else {
			message = "The declared result of this operation was verified."
		}
	case OutcomePending:
		if ru {
			message = "Операция ожидает выполнения или подтверждения."
		} else {
			message = "The operation is awaiting execution or confirmation."
		}
	case OutcomeFailed:
		if ru {
			message = "Операция завершилась ошибкой."
		} else {
			message = "The operation failed."
		}
	case OutcomeBlocked:
		if ru {
			message = "Операция не разрешена или требует настройки."
		} else {
			message = "The operation is not permitted or needs configuration."
		}
	case OutcomeCancelled:
		if ru {
			message = "Обработка отменена."
		} else {
			message = "Processing was cancelled."
		}
	case OutcomePartial:
		if ru {
			message = "Операция выполнена частично."
		} else {
			message = "The operation was partially completed."
		}
	case OutcomeUnknown:
		if ru {
			message = "Окончательный результат операции неизвестен."
		} else {
			message = "The final result of the operation is unknown."
		}
	}
	if r.Cause != nil {
		if ru {
			switch r.Cause.Code {
			case "unknown_timezone":
				message = "Часовой пояс не распознан или недоступен. Укажите часовой пояс IANA, например UTC или Europe/Moscow."
			case "insufficient_balance":
				message = "Провайдер сообщил о недостаточном балансе или отсутствии подходящего пакета стандартного API. Проверьте баланс и продукт ключа в настройках подключения."
			case "authentication_failed", "authentication_rejected":
				message = "Сервис отклонил аутентификацию. Точную серверную причину по этому факту установить нельзя."
			case "model_access_denied":
				message = "Провайдер сообщил, что доступ к модели не включён для этого подключения."
			case "credential_product_mismatch":
				message = "Ключ относится к другому продукту API. Проверьте тип подключения и ключ в настройках."
			case "quota_exhausted":
				message = "Провайдер сообщил об исчерпанной квоте или недоступном тарифе."
			case "provider_rate_limited":
				message = "Провайдер ограничил частоту запросов."
			case "host_key_mismatch":
				message = "Ключ сервера не соответствует доверенному ключу. Требуется отдельная проверка доверия."
			case "dns_failed":
				message = "Рабочий исполнитель не смог разрешить адрес сервера."
			case "tcp_refused":
				message = "Сервер отклонил сетевое соединение."
			case "confirmation_expired":
				message = "Срок подтверждения истёк. Для нового действия потребуется действующее подтверждение."
			case "confirmation_rejected", "confirmation_cancelled":
				message = "Действие не было подтверждено пользователем."
			case "queue_full":
				message = "Очередь исполнителя заполнена; запрос не был принят в эту очередь."
			case "storage_busy", "storage_unavailable", "storage_full":
				message = "Хранилище недоступно для этой операции."
			case "delivery_unconfirmed":
				message = "Канал не подтвердил доставку ответа."
			case "timeout":
				message = "Истёк срок ожидания ответа. Это само по себе не доказывает отсутствие внешнего эффекта."
			case "access_unavailable", "scope_missing", "policy_denied":
				message = "Для этой операции нет доступного разрешения в текущем контексте."
			case "not_configured":
				message = "Для операции отсутствует необходимая настройка."
			}
		} else {
			switch r.Cause.Code {
			case "unknown_timezone":
				message = "The time zone is unrecognized or unavailable. Use an IANA time zone such as UTC or Europe/Moscow."
			case "insufficient_balance":
				message = "The provider reported insufficient standard API balance or a missing resource package. Check the balance and API key product in connection settings."
			case "authentication_failed", "authentication_rejected":
				message = "The service rejected authentication. This alone does not establish the server-side cause."
			case "model_access_denied":
				message = "The provider reported that model access is not included for this connection."
			case "credential_product_mismatch":
				message = "The key belongs to a different API product. Check the connection type and key in settings."
			case "quota_exhausted":
				message = "The provider reported an exhausted quota or unavailable plan."
			case "provider_rate_limited":
				message = "The provider limited the request rate."
			case "host_key_mismatch":
				message = "The server key differs from the trusted key. A separate trust review is required."
			case "dns_failed":
				message = "The working executor could not resolve the server address."
			case "tcp_refused":
				message = "The server refused the network connection."
			case "confirmation_expired":
				message = "The confirmation expired. A new action needs a current confirmation."
			case "confirmation_rejected", "confirmation_cancelled":
				message = "The user did not confirm the action."
			case "queue_full":
				message = "The executor queue is full; this queue did not accept the request."
			case "storage_busy", "storage_unavailable", "storage_full":
				message = "Storage is unavailable for this operation."
			case "delivery_unconfirmed":
				message = "The channel did not confirm response delivery."
			case "timeout":
				message = "The response deadline expired. This alone does not prove that no external effect occurred."
			case "access_unavailable", "scope_missing", "policy_denied":
				message = "This operation has no available permission in the current context."
			case "not_configured":
				message = "This operation is missing a required configuration."
			}
		}
	}
	if r.DispatchState == NotDispatched {
		if ru {
			message += " Действие не отправлялось исполнителю."
		} else {
			message += " The action was not dispatched."
		}
	}
	if r.EffectState == EffectStateUnknown {
		if ru {
			message += " Перед повтором требуется сверить возможный внешний результат."
		} else {
			message += " Reconcile a possible external result before retrying."
		}
	}
	return message
}

// RenderObservation formats reviewed metadata and the safe result for a channel renderer.
func RenderObservation(observation Observation, locale string) string {
	if observation.Validate() != nil {
		return RenderResult(DefaultResult(nil), locale)
	}
	text := observation.ObservedAt.UTC().Format(time.RFC3339) + " — " + string(observation.Family) + "/" + observation.Action + ": " + RenderResult(observation.Result, locale)
	r := OwnerProjection(observation.Result)
	if r.Cause != nil && r.Cause.Hop > 0 {
		if strings.HasPrefix(locale, "ru") {
			text += fmt.Sprintf(" Узел цепочки: %d.", r.Cause.Hop)
		} else {
			text += fmt.Sprintf(" Route hop: %d.", r.Cause.Hop)
		}
	}
	for _, fact := range r.Facts {
		if fact.Key == "http_status" && fact.Number != nil {
			text += fmt.Sprintf(" HTTP %d.", *fact.Number)
		}
	}
	return text
}

// Failure constructs a conservative typed failure without exposing exception text.
func Failure(category Category, code, stage string) Result {
	r := DefaultResult(nil)
	r.Outcome = OutcomeFailed
	r.Cause = &Cause{Category: category, Code: code, Stage: stage}
	return Normalize(r)
}

// Blocked records a confirmed pre-dispatch policy or configuration refusal.
func Blocked(category Category, code, stage string) Result {
	r := Failure(category, code, stage)
	r.Outcome = OutcomeBlocked
	r.DispatchState = NotDispatched
	r.EffectKind = EffectNone
	r.EffectState = EffectStateNone
	r.Verification = VerificationNotApplicable
	return Normalize(r)
}

// Success records only the explicitly declared verification scope and criterion.
func Success(scope VerificationScope, verifier string, at time.Time) Result {
	return Normalize(Result{Outcome: OutcomeSucceeded, DispatchState: Dispatched, EffectKind: EffectNone, EffectState: EffectStateNone, Verification: VerificationVerified, VerificationScope: scope, VerifierRef: verifier, CheckedAt: at.UTC()})
}
