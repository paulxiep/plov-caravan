package orders

import billing.Billing
import caravan.rpc.{CallContext, RpcError, RpcTransportError}
import caravan.rpc.json.JsonValue
import caravan.rpc.json.JsonValue.{NumberValue, ObjectValue, StringValue}
import java.util.Base64
import java.util.concurrent.CompletionStage
import scala.collection.immutable.VectorMap
import scala.concurrent.{ExecutionContext, Future}
import scala.jdk.CollectionConverters.*
import scala.jdk.FutureConverters.*
import web.{Answer, AnswerServer, Request}

/** The Orders service, in Scala's own terms: a `Future` for each call, converted where a Java type comes in or goes out.
  *
  *   - `POST /charges?customer=c1&amount=250&currency=USD`: the currency may be left out; the body is the signature, if any
  *   - `POST /refunds?receipt=USD-1`
  */
final class Orders(clients: BillingClients)(using ExecutionContext) extends AnswerServer.Application:
  override def answer(request: Request): CompletionStage[Answer] =
    route(request).recover(Orders.failure).asJava

  private def route(request: Request): Future[Answer] =
    // What the request causes, in any process, is logged under its trace.
    val context = CallContext.background().withTrace(request.traceparent, request.tracestate)
    val query = request.query.asScala
    (request.method, request.path) match
      case ("POST", "/charges") =>
        query.get("amount").flatMap(Orders.cents) match
          case None => Future.successful(Answer.error(400, "amount is a number of cents"))
          case Some(amountCents) =>
            // What the request does not give is left out of the call, so that Billing's own default applies.
            val required = Billing.ChargeArgs.of(query.getOrElse("customer", ""), amountCents)
            val signed = if request.body.isEmpty then required else required.withSignature(request.body)
            charge(context, request, query.get("currency").fold(signed)(signed.withCurrency))
      case ("POST", "/refunds") => refund(context, request, query.getOrElse("receipt", ""))
      case _                    => Future.successful(Answer.error(404, "no such route"))

  private def charge(context: CallContext, request: Request, args: Billing.ChargeArgs): Future[Answer] =
    clients.forRequest(request.traceparent).charge(context, args).asScala.map {
      case Billing.Receipt(amountCents, document, id, note) =>
        val fields = VectorMap[String, JsonValue]("id" -> StringValue(id), "amountCents" -> NumberValue.of(amountCents))
          ++ Option(document).map(bytes => "document" -> StringValue(Base64.getEncoder.encodeToString(bytes)))
          ++ Option(note).map(text => "note" -> StringValue(text))
        Answer.of(200, fields.asJava)
    }

  private def refund(context: CallContext, request: Request, receiptId: String): Future[Answer] =
    clients.forRequest(request.traceparent).refund(context, Billing.RefundArgs.of(receiptId)).asScala
      .map(_ => Answer.of(200, Map[String, JsonValue]("refunded" -> StringValue(receiptId)).asJava))

object Orders:
  /** The largest integer every JSON reader keeps exactly. */
  private val MaxCents = (1L << 53) - 1

  private def cents(text: String): Option[Long] = text.toLongOption.filter(cents => -MaxCents <= cents && cents <= MaxCents)

  private val failure: PartialFunction[Throwable, Answer] = Function.unlift(error =>
    RpcError.unwrap(error) match
      case declined: Billing.CardDeclined =>
        val details = ObjectValue(Map[String, JsonValue]("reason" -> StringValue(declined.details().reason())).asJava)
        Some(logical(402, declined.code(), declined.getMessage, "details" -> details))
      case missing: Billing.NotFound => Some(logical(404, missing.code(), missing.getMessage))
      case unavailable: RpcTransportError =>
        unavailable.printStackTrace()
        Some(Answer.error(502, "Billing is unavailable"))
      case _ => None
  )

  private def logical(status: Int, code: String, message: String, rest: (String, JsonValue)*): Answer =
    Answer.of(status, (VectorMap[String, JsonValue]("error" -> StringValue(code), "message" -> StringValue(message)) ++ rest).asJava)
